import { createHash } from 'node:crypto'
import { estimate, usesVision } from './jobs.js'

const pageSize = 128
const key = suffix => createHash('sha256').update('import-queue-v1:' + suffix).digest('hex')
const retryable = new Set(['failed', 'interrupted', 'cancelled', 'review'])
const outcomes = { 已完成: 'done', 待复核: 'review', 已取消: 'cancelled', 已中断: 'interrupted' }

// 每库一条队列。分段写入，避免大清单超过原生记录上限；每项结束只更新其所在页。
export function createImportQueue(config, getWorker, jobs) {
  let loading
  async function record(mode, suffix, value) {
    return (await getWorker()).request('kb_record', { mode, key: key(suffix), record: value }, undefined, 10000)
  }
  function snapshot(batch) {
    if (!batch) return { entries: [], running: false }
    const job = jobs.snapshot()
    return { id: batch.id, root: config.root, running: batch.running, warning: batch.warning,
      entries: batch.entries.map(({ index, path, size, state, reason, saved, jobId }) => ({
        index, path, size, state, reason, saved, jobId,
        ...(state === 'running' && jobId && jobId === job?.id && { stage: job.stage, done: job.done, total: job.total }),
      })) }
  }
  async function savePage(batch, offset) {
    const entries = batch.entries.slice(offset, offset + pageSize).map(({ path, size, state, reason, saved, jobId }) => ({
      path, size, state, reason, revision: saved?.revision, jobId,
    }))
    await record('put', batch.id + ':' + offset, { entries })
  }
  async function save(batch) {
    const previous = await record('get', 'latest')
    const count = batch.entries.length
    for (let i = 0; i < count; i += pageSize) await savePage(batch, i)
    await record('put', 'latest', { id: batch.id, count })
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
      for (const { path, size, state, reason, revision, jobId } of page.entries) {
        if (typeof path !== 'string') return
        const saved = revision && { path: '资料/' + path, revision }
        entries.push({ index: entries.length, path, size, reason, saved, jobId,
          state: ['running', 'queued', 'waiting'].includes(state) ? 'interrupted' : state })
      }
    }
    return { id: meta.id, entries, running: false, restored: true }
  }
  async function execute(batch, item) {
    const { signal } = batch.controller
    const worker = await getWorker()
    const { info } = await estimate(config, 'kb_import', item.saved, (op, args) => worker.request(op, args, signal))
    signal.throwIfAborted()
    const selected = usesVision(config, item.path) ? { provider: config.visionProvider, model: config.visionModel } : undefined
    const task = jobs.start('kb_import', item.saved, info, { signal, selected })
    item.jobId = jobs.snapshot().id
    await task.catch(() => {}) // 以事务结算后的任务状态为准，包括取消和待复核。
    const result = await jobs.status(item.jobId)
    item.state = outcomes[result?.state] || 'failed'
    item.reason = result ? result.reason || '' : '任务状态不可用'
  }
  async function run(batch) {
    try {
      for (const item of batch.entries) {
        if (batch.stopped) break
        if (item.state !== 'queued') continue
        item.state = 'running'; item.reason = ''; item.jobId = undefined
        try { await execute(batch, item) }
        catch { item.state = batch.stopped ? 'cancelled' : 'failed'; item.reason = batch.stopped ? '' : '请检查原件与解析设置' }
        await savePage(batch, item.index - item.index % pageSize).catch(() => { batch.warning = '任务状态未保存' })
      }
      if (batch.stopped) {
        for (const item of batch.entries) if (item.state === 'queued') item.state = 'cancelled'
        await save(batch).catch(() => { batch.warning = '任务状态未保存' })
      }
    } finally { batch.running = false }
  }
  async function start(batch, indexes) {
    batch.approved = false
    batch.running = true
    batch.warning = ''
    batch.controller = new AbortController()
    batch.stopped = false
    for (const item of batch.entries) {
      if (indexes.has(item.index) && item.saved && (item.state === 'waiting' || retryable.has(item.state))) item.state = 'queued'
      else if (item.state === 'waiting') { item.state = 'failed'; item.reason = '上传失败' }
    }
    try { await save(batch) }
    catch (err) {
      for (const item of batch.entries) if (item.state === 'queued') item.state = 'interrupted'
      batch.running = false
      throw err
    }
    batch.task = run(batch)
  }
  function cancel(batch) {
    if (!batch) return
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
