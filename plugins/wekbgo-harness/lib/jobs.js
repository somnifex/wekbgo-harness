import { createHash, randomUUID } from 'node:crypto'
import { statfs } from 'node:fs/promises'
import { libraryRoot } from './config.js'
import { visionImport } from './vision.js'

const hash = value => createHash('sha256').update(JSON.stringify(value)).digest('hex')
const latest = hash('latest-job-v1')
const active = job => job?.state === '进行中'
const visualFile = /[.](pdf|png|jpe?g|bmp|tiff?|webp|gif)$/i
export const usesVision = (config, path) => visualFile.test(path) && (config.parser === 'vlm' || config.parser === 'mineru' && config.mineruMode === 'compatible' && config.mineruLayout === 'vision')
const mb = size => (size / 1048576).toFixed(2) + ' MB'

export async function estimate(config, method, args, run) {
  if (method === 'kb_import') {
    const info = await run('kb_preflight', { path: args.path, revision: args.revision, confirm: config.parseAll })
    const lines = [mb(info.size)]
    if (visualFile.test(args.path)) {
      lines.push(info.pages ? info.pages + ' 页' : '页数待核实')
      if (config.parser === 'mineru' && config.mineruMode === 'cloud') lines.push('最多上传 ' + config.parseBudget + ' 片')
      if (usesVision(config, args.path) || config.parser === 'mineru' && config.mineruMode === 'compatible') {
        lines.push(info.pages ? '增强 ' + info.selected + ' 页' : '增强范围待核实', '最多调用 ' + config.parseBudget + ' 次')
        if (usesVision(config, args.path)) lines.push('最多输出 ' + config.outputBudget + ' 词元')
      }
    }
    return { lines, info }
  }
  const info = await run('kb_preflight', { mode: 'reindex' })
  const root = libraryRoot(config.root)
  const disk = await statfs(root).catch(() => null)
  if (disk && disk.bavail * disk.bsize < info.disk) throw new Error('索引空间不足，请释放磁盘空间')
  const model = { local: config.embeddingPackage ? '本地语义模型' : '本地词形匹配', bge: 'BGE' }[config.embeddingProvider] || config.embeddingModel
  const lines = [info.documents + ' 份资料 · ' + mb(info.size), '向量模型 · ' + model, '当前索引 · ' + mb(info.disk),
    disk ? '可用空间 · ' + mb(disk.bavail * disk.bsize) : '可用空间未知',
    ['openai','ollama'].includes(config.embeddingProvider) ? '向量化费用按服务计费' : '本地向量化']
  return { lines, info }
}

// 会话和管理页共享同一任务。进度只保存计数、库内路径和版本，正文断点单独存放。
export function createJobs(config, getWorker, host = {}) {
  let current, running, controller, signature, stopped = false
  const record = async (mode, key, value, signal) => (await getWorker()).request('kb_record', { mode, key, record: value }, signal, 10000)
  const snapshot = () => current && structuredClone(current)
  async function status(id) {
    if (current && (!id || id === current.id)) return snapshot()
    const job = await record('get', id ? hash(['job', id]) : latest)
    if (current && !id) return snapshot()
    if (!job?.id || !['kb_import','kb_reindex','kb_update'].includes(job.method) || id && id !== job.id) return null
    if (active(job)) job.state = '已中断'
    return job
  }
  async function save(job) {
    const value = structuredClone(job)
    await record('put', hash(['job', job.id]), value)
    await record('put', latest, value)
  }
  function cancel(id) {
    if (active(current) && id === current.id) controller.abort()
  }
  function start(method, args, info, exec) {
    if (stopped) throw new Error('插件已停用')
    const identity = hash([method, args.path, args.mode, args.revision])
    if (running) {
      if (method === 'kb_reindex' && signature === identity) return running
      throw new Error('已有任务进行中')
    }
    signature = identity
    controller = new AbortController()
    const signal = exec?.signal ? AbortSignal.any([exec.signal, controller.signal]) : controller.signal
    const job = current = { id: randomUUID(), method, mode: args.mode, path: args.path, revision: args.revision, state: '进行中',
      stage: method === 'kb_import' ? '解析' : method === 'kb_update' ? '更新' : '扫描', done: 0, total: info.pages || info.documents || 0, started: Date.now(),
      calls: 0, cached: 0, embeddings: 0, reused: 0, outputTokens: 0,
      usage: { inputTokens: 0, outputTokens: 0, inputReports: 0, outputReports: 0 } }
    function progress(event) {
      if (signal.aborted || !active(job)) return
      if (event.stage === '向量化') {
        job.embeddings += event.calls || 0
        job.reused += event.cached || 0
        return
      }
      if (event.stage) job.stage = event.stage
      job.calls += event.calls || 0
      job.cached += event.cached || 0
      // 预算含未退回的预留量。单独记录宿主实际返回的用量，缺项不按零消耗结算。
      job.outputTokens += event.tokens || 0
      if (event.usage?.inputTokens != null) {
        job.usage.inputReports++
        job.usage.inputTokens += event.usage.inputTokens
      }
      if (event.usage?.outputTokens != null) {
        job.usage.outputReports++
        job.usage.outputTokens += event.usage.outputTokens
      }
      if (event.total) { job.done = event.done; job.total = event.total }
    }
    const run = async (op, params) => (await getWorker()).request(op, params, signal, 900000, progress)
    const checkpoint = {
      ref: (key, item, layout) => ({ key, page: item.page, layout, digest: hash([args.revision, key, Buffer.from(JSON.stringify(item)).toString('base64')]) }),
      load: async key => {
        const entry = await record('get', key, undefined, signal)
        if (!entry?.payload || entry.sum !== hash([key, entry.payload])) return null
        try { return JSON.parse(Buffer.from(entry.payload, 'base64').toString()) } catch { return null }
      },
      put: async (key, value) => {
        signal.throwIfAborted()
        const payload = Buffer.from(JSON.stringify(value)).toString('base64')
        await record('put', key, { payload, sum: hash([key, payload]) }, signal)
        await save(job)
      },
    }
    async function execute() {
      try {
        await save(job)
        signal.throwIfAborted()
        let request = args
        if (method === 'kb_import' && usesVision(config, args.path) && !exec?.selected?.localOnly) {
          if (!exec) throw new Error('请在会话中使用视觉模型导入')
          request = await visionImport(host, config, { jobId: job.id, agent: exec.agent, signal, selected: exec.selected, source: info }, run, args.path, args.revision, { checkpoint, progress })
        }
        signal.throwIfAborted()
        const result = await run(method, request)
        // 最终对账在本地执行。只清除有冲突的页，保留已通过的断点。
        for (const ref of request.pageRefs || []) {
          if (result.review?.includes(ref.page)) {
            try { await record('remove', ref.key) } catch { job.warning = '待复核页缓存清理失败' }
          }
        }
        job.report = { indexed: Number(result.indexed), review: result.review, engine: result.engine, pages: result.pages }
        job.done = job.total = method === 'kb_reindex' ? result.indexed ?? job.total : result.pages || job.total || 1
        if (method === 'kb_update') {
          job.revision = result.revision
          job.warning = result.warning
        }
        job.state = result.indexed === false && result.review?.length ? '待复核' : '已完成'
        return { ...result, jobId: job.id, calls: job.calls, usage: { ...job.usage }, outputTokens: job.outputTokens, cacheHits: job.cached, embedded: job.embeddings, reused: job.reused }
      } catch (err) {
        const uncertain = /结果未知|连接中断/.test(err.message)
        job.state = uncertain ? '已中断' : signal.aborted ? '已取消' : '失败'
        if (!signal.aborted && (err.code === 'PARSE_BUDGET' || Number.isInteger(err.reviewPage))) {
          job.state = '待复核'
          if (Number.isInteger(err.reviewPage)) job.report = { review: [err.reviewPage] }
        }
        job.reason = uncertain ? '请检查索引状态' : signal.aborted ? undefined : /^(解析预算|模型图片|视觉模型|请选择支持|请在会话|版本冲突|知识库操作|页面图像|文档版本|转录结果|版面结果|索引空间|本地 MinerU |本地文档|旧版 Office)/.test(err.message) ? err.message.slice(0, 80) : '检查原件与模型配置'
        throw err
      } finally {
        job.ended = Date.now()
        try { await save(job) } catch { job.warning = '任务状态未保存' }
        running = undefined
      }
    }
    running = execute()
    return running
  }
  return { start, status, snapshot, cancel, async close() { stopped = true; controller?.abort(); await running?.catch(() => {}) } }
}
