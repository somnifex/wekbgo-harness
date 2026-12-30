import { createHash } from 'node:crypto'
import { estimate, usesVision, failureInfo } from './jobs.js'
import { createParsePlan, isRecognition } from './parsePlan.js'
import { check } from './tools.js'

const pageSize = 128
const key = suffix => createHash('sha256').update('import-queue-v1:' + suffix).digest('hex')
const retryable = new Set(['retained','failed', 'interrupted', 'cancelled', 'review'])
const outcomes = { 已完成: 'done', 待复核: 'review', 已取消: 'cancelled', 已中断: 'interrupted' }

// 每库一条队列。分段写入，避免大清单超过原生记录上限；每项结束只更新其所在页。
export function createImportQueue(config, getWorker, jobs, recordWorker = getWorker, host = {}) {
  let loading
  async function record(mode, suffix, value) {
    return (await recordWorker()).request('kb_record', { mode, key: key(suffix), record: value }, undefined, 10000)
  }
  function snapshot(batch) {
    if (!batch) return { entries: [], running: false }
    const job = jobs.snapshot()
    return { id: batch.id, root: config.root, attempt: batch.attempt, approved: batch.approved, started: batch.started, running: batch.running, warning: batch.warning, recognition: batch.prompt,
      entries: batch.entries.map(({ index, path, size, state, reason, error, saved, jobId }) => ({
        index, path, size, state, reason, error, saved, jobId,
        ...(state === 'running' && jobId && jobId === job?.id && { stage: job.stage, done: job.done, total: job.total }),
      })) }
  }
  async function savePage(batch, offset) {
    const entries = batch.entries.slice(offset, offset + pageSize).map(({ path, size, state, reason, error, saved, jobId }) => ({
      path, size, state, reason, error, revision: saved?.revision, original: saved?.path, jobId,
    }))
    await record('put', batch.id + ':' + offset, { entries })
  }
  async function save(batch) {
    const previous = await record('get', 'latest')
    const count = batch.entries.length
    for (let i = 0; i < count; i += pageSize) await savePage(batch, i)
    await record('put', 'latest', { id: batch.id, count, attempt: batch.attempt, schema: 2 })
    batch.persisted = true
    if (previous?.id && previous.id !== batch.id) await clear(previous, false).catch(() => {})
  }
  async function clear({ id, count, entries }, latest = true) {
    if (latest) await record('remove', 'latest')
    for (let i = 0; i < Math.min(count ?? entries.length, 10000); i += pageSize) await record('remove', id + ':' + i)
  }
  async function load() {
    const meta = await record('get', 'latest')
    if (!meta?.id || !Number.isInteger(meta.count) || meta.count < 1 || meta.count > 10000) return
    const entries = []
    for (let i = 0; i < meta.count; i += pageSize) {
      const page = await record('get', meta.id + ':' + i)
      if (page?.entries?.length !== Math.min(pageSize, meta.count - i)) return
      for (const { path, size, state, reason, error, revision, original, jobId } of page.entries) {
        if (typeof path !== 'string') return
        if (revision && (!/^[0-9a-f]{64}$/.test(revision) || original && original !== path && original !== '资料/' + path)) return
        const saved = revision && { path: original || '资料/' + path, revision }
        if (saved) {
          try { check('kb_import', saved) } catch { return }
        }
        if (state === 'running' && saved && jobId) {
          const job = await jobs.status(jobId)
          if (job?.path === saved.path && job.revision === saved.revision && outcomes[job.state]) {
            entries.push({ index: entries.length, path, size, saved, jobId, reason: job.reason, error: job.error, state: outcomes[job.state] })
            continue
          }
        }
        entries.push({ index: entries.length, path, size, reason, error, saved, jobId,
          state: ['running', 'queued', 'waiting'].includes(state) ? 'interrupted' : state })
      }
    }
    return { id: meta.id, entries, running: false, restored: true }
  }
  async function authorize(batch, item, selected) {
    if (selected.localOnly || !config.reviewPreset && host.hasPageGrant?.(selected)) return
    const { signal } = batch.controller
    signal.throwIfAborted()
    const token = crypto.randomUUID()
    batch.prompt = { token, path: item.saved.path, summary: selected.summary, canRemember: !!config.registration && !config.reviewPreset }
    const abort = () => batch.decide?.('stop')
    const timer = setTimeout(() => batch.decide?.('skip'), 10 * 60 * 1000)
    const choice = await new Promise(resolve => {
      batch.decide = resolve
      signal.addEventListener('abort', abort, { once: true })
    })
    clearTimeout(timer)
    signal.removeEventListener('abort', abort)
    batch.prompt = batch.decide = undefined
    signal.throwIfAborted()
    if (choice === 'remember') await host.rememberPages(selected)
    else if (choice !== 'once') return false
  }
  async function execute(batch, item) {
    const { signal } = batch.controller
    const worker = await getWorker()
    const { info } = await estimate(config, 'kb_import', item.saved, (op, args) => worker.request(op, args, signal))
    signal.throwIfAborted()
    if (info.revision !== item.saved.revision) throw new Error('版本冲突')
    let selected = usesVision(config, item.saved.path) ? { provider: config.visionProvider, model: config.visionModel } : undefined
    if (selected && isRecognition(config) && (config.parser === 'smart' || config.splitDelivery)) {
      selected = await createParsePlan(host, config, item.saved, info, (op,args) => worker.request(op,args,signal), signal)
      if (await authorize(batch, item, selected) === false) {
        item.state = 'retained'
        item.reason = '未授权发送页图，可稍后重试'
        return
      }
      signal.throwIfAborted()
    }
    const task = jobs.start('kb_import', item.saved, info, { signal, selected, queued: batch.queued, batch: batch.id, attempt: batch.attempt }).catch(() => {})
    item.jobId = jobs.snapshot().id
    await savePage(batch, item.index - item.index % pageSize).catch(() => { batch.warning = '清单未保存，任务仍在运行' })
    await task.catch(() => {}) // 以事务结算后的任务状态为准，包括取消和待复核。
    const result = await jobs.status(item.jobId)
    item.state = outcomes[result?.state] || 'failed'
    if (result?.warning) batch.warning = result.warning
    item.error = result?.error
    item.reason = result ? result.reason || [Number.isInteger(result.report?.indexedPages) && result.report.indexedPages + ' 页可搜索', result.report?.review?.length && result.report.review.length + ' 页待复核', result.report?.figureIssues && result.report.figureIssues + ' 张图片待处理', Object.keys(result.report?.figureReview || {}).length && Object.keys(result.report.figureReview).length + ' 页图片定位待复核'].filter(Boolean).join(' · ') : '任务状态不可用'
  }
  async function run(batch) {
    try {
      for (const item of batch.entries) {
        if (batch.stopped) break
        if (item.state !== 'queued') continue
        item.state = 'running'; item.error = undefined; item.reason = ''; item.jobId = undefined
        try { await execute(batch, item) }
        catch (err) {
          item.state = batch.interrupted ? 'interrupted' : batch.stopped ? 'cancelled' : 'failed'
          item.error = batch.stopped ? undefined : failureInfo(err, item.jobId ? '任务记录' : '预检')
          item.reason = item.error?.message || ''
        }
        await savePage(batch, item.index - item.index % pageSize).catch(() => { batch.warning = '任务状态未保存' })
      }
      if (batch.stopped) {
        for (const item of batch.entries) if (item.state === 'queued') item.state = batch.interrupted ? 'interrupted' : 'cancelled'
        await save(batch).catch(() => { batch.warning = '任务状态未保存' })
      }
    } finally { batch.running = false }
  }
  async function start(batch, indexes) {
    batch.approved = false
    batch.interrupted = false
    batch.queued = Date.now()
    batch.running = true
    batch.warning = ''
    batch.controller = new AbortController()
    batch.stopped = false
    for (const item of batch.entries) {
      if (indexes.has(item.index) && item.saved && (item.state === 'waiting' || retryable.has(item.state))) item.state = 'queued'
      else if (item.state === 'waiting') { item.state = 'failed'; item.reason = '上传失败' }
    }
    const ready = save(batch)
    batch.task = ready.then(() => run(batch), () => {})
    try { await ready }
    catch (err) {
      for (const item of batch.entries) if (item.state === 'queued') item.state = 'interrupted'
      batch.running = false
      throw err
    }
  }
  function cancel(batch, interrupted = false) {
    if (!batch) return
    batch.interrupted = interrupted
    batch.stopped = true
    batch.controller?.abort()
    if (!batch.running) {
      for (const item of batch.entries) if (item.state === 'waiting') item.state = 'cancelled'
      batch.approved = false
    }
    return batch.task
  }
  return { start, cancel, snapshot, clear, save: batch => save(batch), saveItem: (batch, item) => savePage(batch, item.index - item.index % pageSize), restore: () => loading ??= load().catch(err => { loading = undefined; throw err }) }
}
