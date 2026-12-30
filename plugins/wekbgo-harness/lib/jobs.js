import { createVisionRuntime } from './visionRequest.js'
import { createHash, randomUUID } from 'node:crypto'
import { statfs } from 'node:fs/promises'
import { libraryRoot } from './config.js'
import { isRecognition, visualFile, withFigures } from './parsePlan.js'
import { figureImport } from './figureUnderstanding.js'
import { visionImport } from './vision.js'

const hash = value => createHash('sha256').update(JSON.stringify(value)).digest('hex')
const latest = hash('latest-job-v1')
const recent = hash('recent-imports-v1')
const active = job => job?.state === '进行中'
export const usesVision = (config, path) => withFigures(config,path) || visualFile.test(path) && (isRecognition(config) || config.parser === 'mineru' && config.mineruMode === 'compatible' && config.mineruLayout === 'vision')
const mb = size => (size / 1048576).toFixed(2) + ' MB'

// 只持久化已知诊断，不把服务响应或凭据写入任务。
export function failureInfo(err, stage) {
  const code = /^[A-Z][A-Z_0-9]{1,40}$/.test(err.code) ? err.code : 'UNKNOWN'
  const message = /^(已保留原件|无法确认识别范围|请先保存知识库|PDF 需要打开密码|本地解析器|未找到文件|响应过大|知识库任务已满|模型返回无效向量|向量维度|模型图片|视觉模型|请选择支持|请在会话|版本冲突|知识库操作|知识库繁忙|页面图像|文档版本|转录结果|版面结果|索引空间|本地 MinerU |本地文档|页面断点|旧版 Office)/.test(err.message) ? err.message.slice(0, 80) : ({ 预检: '无法读取文件或确认页数，请检查格式及解析组件', 向量化: '向量写入失败，请检测向量模型' }[stage] || '处理未完成，请检查解析组件与模型连接')
  return { code, stage, message, page: err.reviewPage ?? err.failedPage, retryable: !['PDF_PASSWORD','LIMIT','NOT_FOUND','BAD_PATH','CONFLICT'].includes(code) }
}

export async function estimate(config, method, args, run) {
  if (method === 'kb_import') {
    const images = withFigures(config,args.path) && !args.page && !args.transcript
    if (args.figure && (!images || !args.supplement)) throw new Error('请先在智能解析中开启图片分离与智能理解')
    const info = await run('kb_preflight', { path: args.path, revision: args.revision, confirm: config.parseAll, ...(usesVision(config, args.path) && { mode: 'vision', ...(images && { images:true, supplement:!!args.supplement, ...(args.figure && {figure:args.figure}) }), ...(config.parser === 'vlm' && { nativeOnly:true }), ...(isRecognition(config) && (config.parser === 'smart' || config.splitDelivery) && { nativeOnly: true, ...(args.transcript && { transcript:true }), scope: config.recognitionScope, page: args.page }) }) })
    if (args.figure) {
      if (info.target?.id !== args.figure || !info.target.asset || info.selected) throw new Error('文档版本已变化')
      return { lines: ['第 ' + info.target.page + ' 页 · 1 张图片'], info }
    }
    const lines = [mb(info.size)]
    if (visualFile.test(args.path)) {
      lines.push(info.pages ? info.pages + ' 页' : '页数待核实')
      if (usesVision(config, args.path) || config.parser === 'mineru' && config.mineruMode === 'compatible') {
        lines.push(Number.isInteger(info.selected) ? '增强 ' + info.selected + ' 页' : '增强范围待核实')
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
  // 导入面板关闭后仍可从文件行回到最近的解析记录。完整报告按任务编号单独保存。
  let history
  async function imports() {
    if (!history) {
      const saved = await record('get', recent)
      history ??= Array.isArray(saved) ? saved.slice(0, 200) : []
    }
    return history
  }
  async function status(id) {
    if (current && (!id || id === current.id)) return snapshot()
    const job = await record('get', id ? hash(['job', id]) : latest)
    if (current && !id) return snapshot()
    if (!job?.id || !['kb_import','kb_reindex','kb_update','kb_save'].includes(job.method) || id && id !== job.id) return null
    if (active(job)) job.state = '已中断'
    return job
  }
  let writes = Promise.resolve()
  function save(job) {
    job.sequence++
    job.updated = Date.now()
    const value = structuredClone(job)
    value.persistence = '已保存'
    const write = async () => {
      await record('put', hash(['job', job.id]), value)
      await record('put', latest, value)
      if (job.sequence === value.sequence) job.persistence = '已保存'
    }
    job.persistence = '保存中'
    writes = writes.catch(() => {}).then(write).catch(error => { job.persistence = '保存失败'; throw error })
    return writes
  }
  function cancel(id) {
    if (active(current) && id === current.id) controller.abort()
  }
  function start(method, args, info, exec) {
    if (stopped) throw new Error('插件已停用')
    const identity = hash([method, args.path, args.mode, args.revision, args.page, args.transcript])
    if (running) {
      if (method === 'kb_reindex' && signature === identity) return running
      throw new Error('已有任务进行中')
    }
    signature = identity
    controller = new AbortController()
    const signal = exec?.signal ? AbortSignal.any([exec.signal, controller.signal]) : controller.signal
    let lastSaved = Date.now()
    const job = current = { schema: 2, sequence: 0, batch: exec?.batch, attempt: exec?.attempt, id: randomUUID(), method, mode: args.mode, path: args.path, revision: args.revision, state: '进行中',
      stage: method === 'kb_import' ? '解析' : method === 'kb_update' || method === 'kb_save' ? '更新' : '扫描', done: 0, total: info.pages || info.documents || 0, started: Date.now(),
      reviewJobId: exec?.reviewJobId,
      scope: exec?.correction ? '人工校正 · 第 ' + exec.correction.page + ' 页' : args.transcript ? 'VLM 全文转录 · ' + (args.page ? '第 ' + args.page + ' 页' : '整份文档') : args.page ? '第 ' + args.page + ' 页' : args.refresh ? '全部页面' : undefined,
      queuedMs: exec?.queued ? Date.now() - exec.queued : 0,
      calls: 0, cached: 0, embeddings: 0, reused: 0, outputTokens: 0,
      usage: { inputTokens: 0, outputTokens: 0, inputReports: 0, outputReports: 0 } }
    function progress(event) {
      if (signal.aborted || !active(job)) return
      if (event.stage === '向量化') {
        job.stage = '向量化'
        job.embeddings += event.calls || 0
        job.reused += event.cached || 0
        return
      }
      if (event.requests) job.requests = event.requests
      if (event.thinking) job.thinking = event.thinking
      if (event.stage) job.stage = event.stage
      job.calls += event.calls || 0
      job.cached += event.cached || 0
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
      if (event.stage === '逐页解析') {
        job.lastPage = event.done
        job.scanMs = (job.scanMs || 0) + (event.scanMs || 0)
        job.writeMs = (job.writeMs || 0) + (event.writeMs || 0)
        if (Date.now() - lastSaved > 1200 || event.done === event.total) {
          lastSaved = Date.now()
          save(job).catch(() => {})
        }
      }
    }
    const run = async (op, params) => (await getWorker()).request(op, params, signal, ['kb_import','kb_reindex'].includes(op) ? 21600000 : 900000, progress)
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
    const visionHost = Object.assign(Object.create(host), { visionRuntime: createVisionRuntime(config, progress) })
    async function execute() {
      try {
        await save(job)
        signal.throwIfAborted()
        let request = exec?.selected?.nativeOnly ? { ...args, nativeOnly: true } : args
        if (exec?.selected?.reason) job.warning = exec.selected.reason
        if (exec?.selected?.model) job.model = exec.selected.provider + ' · ' + exec.selected.model
        if (method === 'kb_import' && exec?.correction) {
          request = {path:args.path,revision:args.revision,images:true,correction:exec.correction}
        } else if (method === 'kb_import' && exec?.selected?.images) {
          request = await figureImport(visionHost, config, args, info, exec.selected, signal, run, checkpoint, progress, exec.agent)
        } else if (method === 'kb_import' && (exec?.selected?.transcript || usesVision(config, args.path)) && !exec?.selected?.localOnly) {
          if (isRecognition(config) && (config.parser === 'smart' || config.splitDelivery) && (!exec?.selected?.pages || exec.selected.path !== args.path || exec.selected.revision !== args.revision)) throw new Error('请重新确认识别范围')
          if (!exec) throw new Error('请在会话中使用视觉模型导入')
          request = await visionImport(visionHost, exec.selected?.transcript ? { ...config, parser:'vlm' } : config, { jobId: job.id, agent: exec.agent, signal, selected: exec.selected, source: info }, run, args.path, args.revision, { checkpoint, progress })
        }
        signal.throwIfAborted()
        const result = await run(method, request)
        if (result.revision) job.revision = result.revision
        // 最终对账在本地执行。只清除有冲突的页，保留已通过的断点。
        for (const ref of request.pageRefs || []) {
          if (result.review?.includes(ref.page)) {
            try { await record('remove', ref.key) } catch { job.warning = '待复核页缓存清理失败' }
          }
        }
        job.report = { version: 2, revisions: result.revisions, skipped: result.skipped, indexed: Number(result.indexed), review: result.review, engine: result.engine, pages: result.pages, indexedPages: result.indexedPages, issues: result.issues, figures:result.figures, figureIssues:result.figureIssues, figureReview:result.figureReview, sources: result.sources, timing: result.timing }
        job.done = job.total = method === 'kb_reindex' ? result.indexed ?? job.total : result.pages || job.total || 1
        if (method === 'kb_update' || method === 'kb_save') {
          job.path = result.path || job.path
          job.revision = result.revision
          job.warning = result.warning
        }
        job.state = result.figureIssues || Object.keys(result.figureReview || {}).length || (Array.isArray(result.review) ? result.review.length : Object.values(result.review || {}).some(pages => pages.length)) ? '待复核' : '已完成'
        return { ...result, jobId: job.id, calls: job.calls, usage: { ...job.usage }, outputTokens: job.outputTokens, cacheHits: job.cached, embedded: job.embeddings, reused: job.reused }
      } catch (err) {
        const uncertain = /结果未知|连接中断/.test(err.message)
        job.state = stopped || uncertain ? '已中断' : signal.aborted ? '已取消' : '失败'
        job.error = failureInfo(err, job.stage)
        job.errorCode = job.error.code
        job.reason = stopped ? '知识库运行时已关闭，请核对后重试' : uncertain ? '请检查索引状态' : signal.aborted ? undefined : job.error.message
        throw err
      } finally {
        job.ended = Date.now()
        try {
          await save(job)
          if (method === 'kb_import' && job.revision) {
            const { path, revision, id, state } = job
            const previous = (await imports()).find(row => row.path === path && row.revision === revision)
            const attempts = previous ? [previous.id, ...(previous.attempts || [])].slice(0, 10) : []
            history = [{ path, revision, id, state, attempts, started: job.started, ended: job.ended, pages: job.report?.pages }, ...(await imports()).filter(row => row.path !== path).slice(0, 199)]
            await record('put', recent, history)
          }
        } catch {
          job.persistence = '保存失败'
          job.warning = '任务记录未完整保存，请核对原件与索引后恢复'
          await save(job).catch(() => {})
        }
        running = undefined
      }
    }
    running = execute()
    return running
  }
  return { start, status, snapshot, imports, cancel, async close() { stopped = true; controller?.abort(); await running?.catch(() => {}) } }
}
