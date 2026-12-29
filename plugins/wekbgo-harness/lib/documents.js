import { createHash, randomUUID } from 'node:crypto'
import { check } from './tools.js'
import { routeNames } from './config.js'
import { usesVision } from './jobs.js'

const key = createHash('sha256').update('document-actions-v1').digest('hex')
const labels = { move: '移动或重命名', trash: '移入回收站', restore: '恢复', parse: '重新解析' }
const states = { queued: '等待解析', running: '进行中', done: '已完成', retained: '已保留原件', failed: '失败', interrupted: '已中断', cancelled: '已取消', review: '待复核' }

export function browseParams(args, batch, job, history = []) {
  const { types, tags, state, sort, refresh, ...base } = args
  check('kb_list', base, true)
  for (const list of [types, tags]) if (list !== undefined && (!Array.isArray(list) || list.length > 100 || list.some(x => typeof x !== 'string' || !x))) throw new Error('筛选项无效')
  const jobs = Object.create(null)
  for (const { path, revision, id, state } of history) jobs[path] = { revision, id, state }
  for (const item of batch?.entries || []) {
    if (!item.saved || !Object.hasOwn(states, item.state)) continue
    const { path, revision } = item.saved
    // 终态以最近导入为准，排队中和未生成任务编号的失败项以清单为准。
    if (!jobs[path] || !item.jobId || ['queued','running'].includes(item.state)) {
      jobs[path] = { id: item.jobId, revision, state: states[item.state] }
    }
  }
  if (job?.path && job.revision && job.method === 'kb_import' && (!jobs[job.path] || job.state === '进行中' || jobs[job.path].id === job.id || !['等待解析','进行中'].includes(jobs[job.path].state))) jobs[job.path] = { id: job.id, revision: job.revision, state: job.state }
  return { ...base, types, tags, state, sort, refresh: refresh === true, details: true, jobs }
}

// 只在当前库的管理实例中保存一次性确认。任务清单不包含文件正文。
export function createDocuments(config, getWorker) {
  let pending, current, running, stopping = false
  async function status() {
    if (current !== undefined) return structuredClone(current)
    const saved = await (await getWorker()).request('kb_record', { mode: 'get', key })
    if (saved?.rows) {
      for (const row of saved.rows) if (row.state === '等待中') row.state = '已中断'
      saved.running = false
    }
    current ??= saved || null
    return current
  }
  async function execute(worker, task) {
    const save = () => worker.request('kb_record', { mode: 'put', key, record: structuredClone(task) })
    try {
      await save()
      for (const row of task.rows) {
        if (stopping || task.cancelled) { row.state = stopping ? '已中断' : '已取消'; continue }
        const { path, revision, to, key } = row
        try {
          const result = await worker.request('kb_file', { mode: task.mode, path, revision, to, key, confirm: true })
          row.state = result.warning || '已完成'
        } catch (err) { row.state = /中断|超时/.test(err.message) ? '已中断' : '失败，请检查目标占用或版本冲突' }
        await save().catch(() => { task.warning = '任务状态未保存' })
      }
    } finally {
      for (const row of task.rows) if (row.state === '等待中') row.state = '已中断'
      task.running = false
      await save().catch(() => { task.warning = '任务状态未保存' })
    }
  }
  async function submit(args, consent, signal, reparse, busy) {
    const { mode, files } = args
    if (!Object.hasOwn(labels, mode) || !Array.isArray(files) || !files.length || files.length > 100) return { error: '每次请选择 1 至 100 个文件' }
    const signature = JSON.stringify(args)
    const worker = await getWorker()
    signal.throwIfAborted()
    if (busy() || stopping) return { error: '请等待同库任务完成' }
    if (!consent) {
      const destinations = new Set()
      const rows = [], channels = new Set(), targets = ['知识库 · ' + config.root, labels[mode]]
      for (const { path, revision, to, key } of files) {
        check('kb_read', { path })
        if (mode === 'move' || mode === 'restore' && to) {
          check('kb_read', { path: to })
          if (destinations.has(to.toLowerCase())) return { error: '多个文件的目标相同，请分开移动或先改名' }
          destinations.add(to.toLowerCase())
        }
        if (mode === 'parse') {
          if (config.parser !== 'smart' && !config.splitDelivery && usesVision(config, path) && (!config.visionProvider || !config.visionModel)) return { error: '请先选择视觉模型' }
          for (const recipient of routeNames(config, 'kb_import', { path })) channels.add(recipient)
        }
        let item
        try { item = await worker.request('kb_file', { mode: mode === 'parse' ? 'revision' : mode, path, revision, to, key }, signal) }
        catch {
          signal.throwIfAborted()
          return { error: '无法操作 ' + path + '，请核对版本、路径或目标占用情况' }
        }
        rows.push({ path, to, key, revision: item.revision, state: '等待中' })
        targets.push(path + (to ? ' → ' + to : '') + (mode === 'restore' ? ' · ' + key.slice(-8) : mode === 'parse' ? ' · 使用库内原件，无需重传' : ''))
      }
      if (channels.size) targets.push(...channels, '每份文件解析预算 ' + config.parseBudget + ' 次')
      pending = { token: randomUUID(), rows, signature, expires: Date.now() + 60000 }
      return { targets, token: pending.token }
    }
    if (!pending || pending.token !== consent || pending.signature !== signature || pending.expires < Date.now()) return { error: '请重新确认文件清单' }
    const { rows } = pending
    pending = undefined
    if (mode === 'parse') return reparse(rows)
    const task = current = { id: randomUUID(), mode, label: labels[mode], rows, running: true }
    running = execute(worker, task).catch(() => { task.warning = '文件操作中断，请核对原件' }).finally(() => { running = null })
    return { data: { id: task.id } }
  }
  return { submit, status, busy: () => !!running, cancel(id) { if (current?.id === id && running) current.cancelled = true }, close() { stopping = true; return running } }
}
