import { createParsePlan, isRecognition } from './parsePlan.js'
import { modelName, hasOverride } from './recognitionSettings.js'
import { visionModels, resolveVisionRoute } from './recognition.js'
import { createHash, randomUUID } from 'node:crypto'
import pkg from '../package.json' with { type: 'json' }
import { checkLayoutService, ProgramError } from './worker.js'
import { probeVision } from './vision.js'
import { check } from './tools.js'
import { checkOverlap, checkRoot, routeNames, validateSettings } from './config.js'
import { createJobs, estimate, usesVision } from './jobs.js'
import { createDocuments, browseParams } from './documents.js'
import { createImportQueue } from './importQueue.js'

// 只写入当前配置档案下本插件创建的引用，已有的外部引用由其所有者管理。
async function credential(host, config, { channel, value, name, replace }) {
  if (!host.profile?.dir || !host.credentials || !['embedding','rerank','layout','mineru','vision'].includes(channel)) throw new Error()
  const profile = createHash('sha256').update(host.profile.dir).digest('hex').slice(0, 16).toUpperCase()
  const ref = 'WEKBGO_' + profile + '_' + channel.toUpperCase()
  const existing = config[channel + 'Credential']
  if (name && name !== ref && name !== existing) throw new Error()
  const target = name || ref
  const api = host.credentials
  const info = await api.describe(target)
  const writable = target === ref && info.writable === true
  if (value === undefined) return { name: target, configured: info.configured === true, writable }
  if (!writable || name !== ref || info.configured !== replace || typeof value !== 'string' || !value.trim() || value.length > 8192) throw new Error()
  await api.set(ref, value)
  return { name: ref, configured: true, writable, saved: true }
}

// DSH restricts exact Fetch routes to the profile owner. Agent calls always use tools.
export function registerManagement(ctx, config, getWorker, jobs) {
  ctx.connection?.fetch.register(managementRoute(config, getWorker, jobs))
}

export function managementRoute(config, getWorker, jobs = createJobs(config, getWorker), host = {}, recordWorker = getWorker) {
  const instance = randomUUID()
  const historyKey = createHash('sha256').update('suggestions-v1').digest('hex')
  const importQueue = createImportQueue(config, getWorker, jobs, recordWorker, host)
  const planned = isRecognition(config) && (config.parser === 'smart' || config.splitDelivery)
  let stats, organizing
  const importing = () => importBatch?.running || importBatch?.approved && importBatch.expires > Date.now()
  let pendingLayout, pendingMove, pendingRequest, pendingSuggestions, upload, importBatch, importPlanning = false
  // 草稿和人工复核标记只在当前库内保存。管理端无法指定原生记录键。
  let pendingMarks = Promise.resolve()
  function updateMarks(fn) {
    const result = pendingMarks.then(fn)
    pendingMarks = result.catch(() => {})
    return result
  }
  const documents = createDocuments(config, getWorker)
  const busy = () => !!(organizing || importing() || importPlanning || upload && upload.expires > Date.now() || documents.busy())
  async function restore() {
    if (importBatch === undefined) {
      const saved = await importQueue.restore()
      if (importBatch === undefined) importBatch = saved || null
    }
    return importBatch
  }
  async function reparse(rows) {
    const entries = rows.map(({ path, revision }, index) => ({ path, index, state: 'waiting', saved: { path, revision } }))
    const batch = importBatch = { id: randomUUID(), entries, root: config.root, started: true }
    await importQueue.start(batch, new Set(entries.map(item => item.index)))
    return { data: importQueue.snapshot(batch) }
  }
  async function applyOrganization(worker, pending) {
    if (pending.items) {
      const { updates } = await worker.request('kb_suggest', { confirm: true, selections: pending.items.map(item => item.id) })
      const history = pending.items.map((item, i) => ({ ...item, applied: updates[i]?.id === item.id && updates[i].applied }))
      await worker.request('kb_record', { mode: 'put', key: historyKey, record: history })
      return { history }
    }
    const updates = []
    for (const move of pending.moves) {
      try {
        await worker.request('kb_update', { mode: 'move', moves: [move], confirm: true })
        updates.push({ path: move.from, moved: true })
      } catch { updates.push({ path: move.from, moved: false }) }
    }
    return { updates }
  }
  const pendingRoots = new Map()
  async function status() {
    // 顶层 error 仅表示请求失败。保留磁盘和任务详情里的原始 error 字段。
    const { error: jobError, ...job } = await jobs.status() ?? {}
    const row = host.libraries?.find(r => r.root === config.root)
    const recognition = isRecognition(config) && {
      model: modelName(config), local: hasOverride(row?.recognition, 'vision'),
      quality: config.recognitionQuality, offline: config.offlineOcr,
    }
    return { ...job, jobError, instance, root: config.root, parser: config.parser, recognition }
  }
  const reply = data => Response.json(data, { headers: { 'Cache-Control': 'no-store' } })
  return {
    path: '/api/wekbgo-harness', methods: ['POST'], requestBody: 'buffered',
    busy,
    snapshot() {
      const job = jobs.snapshot()
      return { stats, state: organizing || documents.busy() ? '正在整理文件' : importBatch?.running ? '后台解析' : importing() ? '正在上传' : job?.state,
        path: job?.path, done: job?.done, total: job?.total }
    },
    close() { return Promise.all([importQueue.cancel(importBatch, true), documents.close(), organizing?.catch(() => {})]) },
    async fetch(request, body) {
      if (request.headers.get('content-type') !== 'application/json') return new Response(null, { status: 415 })
      let op
      try {
        const payload = body ?? await request.json()
        op = payload.op
        const { args = {}, session, consent } = payload
        if (op === 'version') return reply({ version: pkg.version })
        if (op === 'selection' && host.selection) return reply(await host.selection(args))
        if (op === 'status') {
          try { return reply(await status()) }
          catch (err) {
            if (err instanceof ProgramError) throw err
            if (['该目录已登记为知识库', '知识库目录不能互相包含', '找不到所选凭据', '模型服务地址无效', '找不到本地布局模型', '请检查分词器路径与输入词元上限'].includes(err.message)) {
              return reply({ error: err.message })
            }
            if (['ENOENT', 'EACCES', 'EPERM'].includes(err.code)) return reply({ error: '无法访问已配置的目录或模型文件（' + err.code + '）' })
            return reply({ error: '无法读取知识库状态，请核对已有的库目录、解析和检索设置' })
          }
        }
        if (op === 'credential') {
          try {
            const result = await credential(host, config, args)
            if (result.saved && args.channel === 'layout') pendingLayout = undefined
            const response = reply(result)
            if (result.saved) response.headers.set('X-WeKBGo-Credential-Saved', '1')
            return response
          } catch { return reply({ error: '凭据不可用' }) }
        }
        if (op === 'visionModels') return reply({ models: await visionModels(host.llm, request.signal) })
        if (op === 'probeVision') {
          try { return reply({ ok: await probeVision(host, args, request.signal, config) }) }
          catch { return reply({ error: '视觉模型检测失败' }) }
        }
        if (op === 'probeLayout') {
          const test = pendingLayout
          if (!test || test.token !== consent || test.expires < Date.now()) return reply({ error: '请重新确认布局服务' })
          pendingLayout = undefined
          try {
            await checkLayoutService(host, test, request.signal)
            return reply({ ok: true })
          } catch (err) {
            if (err instanceof ProgramError) throw err
            return reply({ error: '布局服务检测失败，请检查地址、凭据和返回格式' })
          }
        }
        if (op === 'validateSettings') {
          pendingLayout = undefined
          try {
            const global = host.readConfig?.() || config
            const row = payload.scopeRoot && host.libraries?.find(r => r.root === payload.scopeRoot)
            const target = row && { ...row, recognition:payload.recognition }
            const layout = await validateSettings(host, global, args, request.signal, target)
            if (layout) {
              if (layout.ref) await credential(host, config, { channel: 'layout', name: layout.ref })
              pendingLayout = { ...layout, token: randomUUID(), expires: Date.now() + 60000 }
              return reply({ layout: layout.url, consent: pendingLayout.token })
            }
            return reply({ ok: true })
          } catch (err) {
            if (err instanceof ProgramError) throw err
            const safe = /^(请同时填写提供方和视觉模型|请选择支持图片的模型|请选择指定的视觉模型|找不到本地布局模型|请选择本地布局模型|找不到所选凭据|请检查本地布局模型及 ONNX Runtime|布局服务需要 HTTPS 或本机地址|模型服务地址无效)$/
            return reply({ error: err.code === 'PARAMETER' || safe.test(err.message) ? err.message : '请检查服务地址、模型和凭据' })
          }
        }
        if (op === 'checkRoot') {
          try {
            if (consent) {
              const pending = pendingRoots.get(consent)
              if (!pending || pending.token !== consent || pending.expires < Date.now()) return reply({ error: '请重新确认知识库目录' })
              pendingRoots.delete(consent)
              const error = await checkOverlap(pending.root, pending.others)
              if (error) return reply({ error })
              return reply({ root: await checkRoot(pending.root, true) })
            }
            const root = await checkRoot(args.root)
            const others = args.others || []
            const error = await checkOverlap(root, others)
            if (error) return reply({ error })
            if (process.platform !== 'win32') return reply({ root })
            for (const [id, entry] of pendingRoots) if (entry.expires <= Date.now()) pendingRoots.delete(id)
            const token = randomUUID()
            pendingRoots.set(token, { root, others, token, expires: Date.now() + 60000 })
            return reply({ root, token })
          }
          catch (err) {
            if (err.message === '请选择知识库目录') return reply({ error: '请填写知识库目录的绝对路径或以 ~/ 开头的路径' })
            if (err.message === '请选择文件夹' || err.code === 'ENOTDIR') return reply({ error: '所选路径包含普通文件，请选择文件夹' })
            if (['EACCES', 'EPERM'].includes(err.code)) return reply({ error: '当前账号没有在该目录创建文件的权限（' + err.code + '）' })
            if (err.code === 'EROFS') return reply({ error: '该目录所在磁盘为只读（EROFS）' })
            return reply({ error: '请选择可读写的知识库目录' })
          }
        }
        if (op === 'librarySession') return reply({ instance })
        if (session !== instance) return reply({ error: '设置已更改，请重新打开' })
        if (op === 'draft' || op === 'reviewMarks') {
          return await updateMarks(async () => {
            const worker = await getWorker()
            const { path, revision, mode, value, page } = args
            if (path) check('kb_read', { path })
            const draft = op === 'draft'
            if (!draft && (!path || !/^[a-f0-9]{64}$/.test(revision))) return reply({ error: '请重新打开原件' })
            const key = createHash('sha256').update(JSON.stringify([op, path || '', draft ? '' : [revision, args.jobId]])).digest('hex')
            const current = await worker.request('kb_record', { mode: 'get', key })
            if (mode === 'get') return reply({ data: current || {} })
            if (draft) {
              if ((current?.version || '') !== (args.version || '')) return reply({ error: '其他窗口已更新草稿，请先复制当前内容' })
              if (mode === 'remove') {
                await worker.request('kb_record', { mode, key })
                return reply({ data: { removed: true } })
              }
              if (!value || typeof value.path !== 'string' || typeof value.content !== 'string' || value.expectedHash && path !== value.path) return reply({ error: '草稿无效' })
              const record = { version: randomUUID(), value: { path: value.path, content: value.content, tags: value.tags, expectedHash: value.expectedHash }, updated: Date.now() }
              await worker.request('kb_record', { mode: 'put', key, record })
              return reply({ data: { version: record.version } })
            }
            if (!Number.isSafeInteger(page) || page < 1 || page > 2000 || !['查看','跳过','确认','撤销'].includes(mode)) return reply({ error: '复核状态无效' })
            const record = current || { marks: {} }
            record.page = page
            if (mode === '撤销') record.marks[page] = '查看'
            else if (mode !== '查看' || !record.marks[page]) record.marks[page] = mode
            await worker.request('kb_record', { mode: 'put', key, record })
            return reply({ data: record })
          })
        }
        if (op === 'history') return reply({ data: { items: await jobs.imports() } })
        if (op === 'trashPreview') {
          check('kb_read', { path: args.path })
          return reply({ data: await (await getWorker()).request('kb_file', { mode: 'peek', path: args.path, key: args.key }, request.signal) })
        }
        if (op === 'components') {
          const info = await (await getWorker()).request('kb_components', {}, request.signal)
          const route = isRecognition(config) && await resolveVisionRoute(host, config, null, request.signal).catch(() => null)
          return reply({ data: { ...info, model: route ? route.provider + ' · ' + route.model : '',
            mode: config.parser, offlineOcr: config.offlineOcr, granted: !!route && host.hasPageGrant?.(route) } })
        }
        if (op === 'recognitionDecision') {
          const batch = importBatch
          if (!batch?.decide || batch.id !== args.batch || batch.prompt.token !== args.token || !['once','remember','skip'].includes(args.choice) || args.choice === 'remember' && !batch.prompt.canRemember) return reply({ error: '请重新核对识别范围' })
          batch.decide(args.choice)
          return reply({ data: { ok: true } })
        }
        if (op === 'sync') {
          if (busy() || jobs.snapshot()?.state === '进行中') return reply({ error: '请等待当前导入完成' })
          if (!['local','bge'].includes(config.embeddingProvider)) return reply({ error: '外部向量服务需用户确认，请使用重建索引' })
          return reply({ data: await (await getWorker()).request('kb_sync', {}, request.signal) })
        }
        if (op === 'documentStatus') return reply({ data: await documents.status() || {} })
        if (op === 'stopDocuments') { documents.cancel(args.id); return reply({ ok: true }) }
        if (op === 'documents') return reply(await documents.submit(args, consent, request.signal, reparse, () => busy() || jobs.snapshot()?.state === '进行中'))
        if (op === 'trash') return reply({ data: await (await getWorker()).request('kb_file', { mode: 'bin' }, request.signal) })
        if (op === 'saveCorrection') {
          const {path,revision,page,figure,asset,status:prior,previous,content} = args
          check('kb_read',{path,page,revision,...(figure && {figure})})
          if (!path || !/^[a-f0-9]{64}$/.test(revision) || !Number.isSafeInteger(page) || page<1 || page>2000 ||
              typeof previous!=='string' || typeof content!=='string' || !content.trim() || content.includes('\0') || content.length>(figure?2000:20000)) return reply({error:'请检查校正内容'})
          let task
          if (figure) {
            const last = (await jobs.imports()).find(row => row.path===path && row.revision===revision)
            if (last) task = await jobs.status(last.id)
            if (!/^[a-f0-9]{64}$/.test(asset) || !['ready','review','pending','failed'].includes(prior)) return reply({error:'请重新打开图片'})
          } else {
            task = args.jobId && await jobs.status(args.jobId)
            const pages = Array.isArray(task?.report?.review) ? task.path===path && task.report.review : task?.report?.review?.[path]
            if (task?.id!==args.jobId || !/[.]pdf$/i.test(path) || !Array.isArray(pages) || !pages.includes(page) || (task.report.revisions?.[path] || task.revision)!==revision) return reply({error:'请重新打开复核任务'})
          }
          if (busy() || jobs.snapshot()?.state==='进行中') return reply({error:'请等待当前任务完成'})
          const correction = {page,previous,content:content.trim(),...(figure && {figure,asset,status:prior})}
          // 人工校正只更新文本索引，远程向量服务仍需确认。
          const channels = routeNames(config,'kb_save')
          if (channels.length) {
            const signature = createHash('sha256').update(JSON.stringify([op,path,revision,correction,channels])).digest('hex')
            if (!consent) {
              const token = randomUUID()
              pendingRequest = {token,signature,expires:Date.now()+60000}
              return reply({token,targets:['保存校正并更新索引 · '+path+' · 第 '+page+' 页',...channels]})
            }
            const pending = pendingRequest
            pendingRequest = undefined
            if (pending?.token!==consent || pending.signature!==signature || pending.expires<Date.now()) return reply({error:'请重新确认'})
          }
          try {
            const result = await jobs.start('kb_import',{path,revision},{},{correction,reviewJobId:task?.reviewJobId || task?.id})
            return reply({data:await jobs.status(result.jobId)})
          } catch (error) {
            return reply({error:error.code==='CONFLICT' || /冲突|版本/.test(error.message) ? '内容已更新，请重新打开后核对' : '保存失败，请检查任务与索引'})
          }
        }
        if (op === 'figures' || op === 'figureImage') {
          const {path, revision, figure} = args
          check('kb_read', {path, ...(revision && {revision}), ...(figure && {figure})})
          const data = await (await getWorker()).request('kb_figures',{path,revision,figure,mode:op === 'figureImage' ? 'image' : 'list'},request.signal)
          return reply({data:{...data,path}})
        }
        if (op === 'render' || op === 'original') {
          const { path, page, revision, offset } = args
          check('kb_read', { path, ...(page !== undefined && { page }), ...(revision && { revision }) })
          if (op === 'original' && (!Number.isSafeInteger(offset) || offset < 0)) return reply({ error: '文件偏移无效' })
          const data = await (await getWorker()).request(op === 'render' ? 'kb_render' : 'kb_original', { path, page, revision, offset }, request.signal)
          return reply({ data: { ...data, path } })
        }
        if (op === 'kb_list') {
          const batch = await restore()
          const params = browseParams(args, batch, jobs.snapshot() || await jobs.status(), await jobs.imports())
          const data = await (await getWorker()).request(op, params, request.signal)
          if (data.facets) stats = { count: data.facets.folders[''] || 0, updated: data.facets.updated }
          return reply({ data })
        }
        if (op === 'removeLibrary' || op === 'deleteLibrary') {
          const row = host.libraries?.find(item => item.root === config.root)
          if (!row || args.root !== row.root || !host.deleteLibrary) return reply({ error: '知识库未登记' })
          const permanent = op === 'deleteLibrary'
          if (permanent && (!row.name || args.confirmName?.trim() !== row.name)) return reply({ error: '确认名称不匹配' })
          try {
            await host.deleteLibrary(row, permanent, args.revision)
            return reply({ ok: true })
          } catch (err) {
            const safe = /^(该目录受保护|知识库目录无效|未找到知识库数据|设置已更新|知识库正在移除|当前设置只读)/
            return reply({ error: err.code === 'PARAMETER' || safe.test(err.message) ? err.message : '操作失败，请检查目录权限和占用情况' })
          }
        }
        if (op === 'importCancel') {
          const batch = importBatch
          if (args.attempt && batch?.attempt !== args.attempt) return reply({ error: '导入批次已更新，请刷新' })
          if (!batch || batch.id !== args.batch) return reply({ error: '导入清单已失效' })
          if (args.uploadOnly && !batch.approved) {
            if (importPlanning && args.attempt && args.attempt === batch.attempt && !batch.started) batch.stopped = true
            return reply({ data: { ok: true } })
          }
          const approved = batch.approved
          if (args.leave && approved && batch.expires > Date.now()) {
            // 浏览器离开时只清理未传完的分片。已保存的部分仍按原授权继续。
            const entry = upload
            if (entry?.batch === batch) {
              if (entry.item?.saving) await entry.item.saving.catch(() => {})
              if (upload === entry) {
                upload = undefined
                if (entry.id) await (await getWorker()).request('kb_upload', { mode: 'cancel', key: entry.id }, undefined, 5000).catch(() => {})
              }
            }
            if (!batch.approved || batch.stopped || batch !== importBatch) return reply({ data: { ok: true } })
            for (const item of batch.entries) if (item.state === 'waiting' && !item.saved) { item.state = 'interrupted'; item.reason = '上传未完成，请重新选择文件' }
            batch.started = true
            await importQueue.start(batch, batch.indexes)
            return reply({ data: { ok: true } })
          }
          importQueue.cancel(batch)
          if (!batch.running && approved) await importQueue.save(batch).catch(() => { batch.warning = '任务状态未保存' })
          if (upload?.batch === batch) {
            const entry = upload; upload = undefined
            if (entry.id) await (await getWorker()).request('kb_upload', { mode: 'cancel', key: entry.id }, undefined, 5000).catch(() => {})
          }
          return reply({ data: { ok: true } })
        }
        if (op === 'importState') {
          await restore()
          const current = jobs.snapshot()
          const entry = current?.method === 'kb_import' && !importBatch?.running && importBatch?.entries.find(row => row.saved?.path === current.path && row.saved?.revision === current.revision)
          if (entry && !current.batch && current.state !== '进行中' && entry.jobId !== current.id) {
            entry.jobId = current.id
            entry.reason = current.reason || (current.report?.review?.length ? current.report.review.length + ' 页待复核' : '')
            entry.state = ({ 已完成:'done', 待复核:'review', 已取消:'cancelled', 已中断:'interrupted' })[current.state] || 'failed'
            await importQueue.saveItem(importBatch, entry).catch(() => { importBatch.warning = '清单未保存，请核对最近任务' })
          }
          return reply({ data: importQueue.snapshot(importBatch) })
        }
        if (op === 'importDismiss') {
          if (!importBatch || args.batch !== importBatch.id || importing() || importPlanning) return reply({ error: '请重新读取导入进度' })
          const batch = importBatch
          importBatch = null
          if (batch.restored || batch.persisted) await importQueue.clear(batch)
          return reply({ data: { ok: true } })
        }
        if (op === 'importPlan') {
          if (upload?.expires <= Date.now()) upload = undefined
          if (busy() || jobs.snapshot()?.state === '进行中') return reply({ error: '请等待当前任务完成' })
          if (!Array.isArray(args.files) || !args.files.length || args.files.length > 10000 || args.files.some(file =>
            typeof file?.path !== 'string' || file.path.length > 2048 || !Number.isSafeInteger(file.size) || file.size < 0)) return reply({ error: '每批请选择 1 至 10000 个文件，路径不能超过 2048 字符' })
          importPlanning = true
          try {
            const worker = await getWorker()
            // 分段预检，避免大量中文长路径超过原生通信的单帧上限。
            const entries = [], seen = new Set(), dirs = new Set()
            for (let offset = 0; offset < args.files.length; offset += 250) {
              const files = args.files.slice(offset, offset + 250).map(({ path, size }) => ({ path, size }))
              const page = await worker.request('kb_upload', { mode: 'plan', files }, request.signal)
              for (const item of page.entries) {
                const key = item.path.toLowerCase()
                if (item.state !== 'skipped') {
                  const parents = key.split('/').slice(0, -1).map((_, i, parts) => parts.slice(0, i + 1).join('/'))
                  if (seen.has(key) || dirs.has(key) || parents.some(p => seen.has(p))) {
                    item.state = 'skipped'; item.reason = '本批次目标路径重复或与目录冲突'
                  } else { seen.add(key); for (const p of parents) dirs.add(p) }
                }
                entries.push(item)
              }
            }
            const waiting = entries.filter(item => item.state === 'waiting')
            if (!planned && waiting.some(item => usesVision(config, item.path)) && (!config.visionProvider || !config.visionModel)) {
              return reply({ error: '请先在文档解析中选择视觉模型，或在对话中导入' })
            }
            const channels = [...new Set(waiting.flatMap(item => routeNames(config, 'kb_import', { path: item.path })))]
            const notices = []
            if (planned && waiting.some(item => usesVision(config, item.path))) notices.push('保存原件后在本机检查页面，按需确认 AI 识别范围。')
            if (['local','auto'].includes(config.parser) && waiting.some(item => /[.]pdf$/i.test(item.path))) {
              const features = await (await getWorker()).request('kb_components', {}, request.signal).catch(() => null)
              if (features && !features.pdf) notices.push('本机暂时无法读取 PDF。原件会保留，请在文档解析中检查读取能力。')
              else if (features && !features.ocr) notices.push('当前仅在本机解析，扫描页可能无法搜索。可在文档解析中启用智能解析，或安装离线文字识别。')
            }
            if (waiting.some(item => usesVision(config, item.path) || config.parser === 'mineru')) {
              if (waiting.some(item => usesVision(config, item.path))) {
                if (config.reviewPreset) notices.push('管理页使用同一视觉模型进行单次复核；智能体预设复核请在对话中执行。')
              }
            }
            const batch = importBatch = { id: randomUUID(), root: config.root, entries: entries.map((item, index) => ({ ...item, index })), approved: false, stopped: false, running: false, expires: Date.now() + 1800000, controller: new AbortController() }
            return reply({ data: { id: batch.id, entries, channels, notices, root: config.root } })
          } finally { importPlanning = false }
        }
        if (op === 'importApprove' || op === 'importStart') {
          const batch = importBatch
          if (!batch || batch.id !== args.batch || !batch.persisted && !batch.restored && batch.expires < Date.now()) return reply({ error: '导入清单已过期，请重新选择文件' })
          if (args.attempt && args.attempt === batch.attempt) {
            if (op === 'importApprove' && args.indexes && JSON.stringify(args.indexes) !== JSON.stringify([...batch.indexes])) return reply({ error: '导入项已变化' })
            if (op === 'importApprove' && (batch.approved || batch.started)) return reply({ data: { ok: true } })
            if (op === 'importStart' && batch.started) return reply({ data: importQueue.snapshot(batch) })
          }
          if (organizing || documents.busy() || importPlanning || upload || batch.running || jobs.snapshot()?.state === '进行中') return reply({ error: '请等待当前任务完成' })
          if (op === 'importApprove') {
            if (batch.approved && batch.expires > Date.now()) return reply({ error: '已有导入进行中' })
            const indexes = args.indexes ?? batch.entries.filter(item => item.state === 'waiting').map(item => item.index)
            if (!Array.isArray(indexes) || !indexes.length || indexes.length > batch.entries.length || indexes.some(index => !Number.isInteger(index) ||
              !['waiting','retained','failed','cancelled','interrupted','review'].includes(batch.entries[index]?.state))) return reply({ error: '导入项无效' })
            const files = indexes.map(index => batch.entries[index])
            if (!planned && files.some(item => usesVision(config, item.path)) && (!config.visionProvider || !config.visionModel)) return reply({ error: '请先选择视觉模型' })
            if (batch.restored || batch.started) {
              const channels = [...new Set(files.flatMap(item => routeNames(config, 'kb_import', item.saved || item)))]
              if (channels.length && !args.confirmed) return reply({ data: { channels } })
            }
            for (const item of files) if (!item.saved) item.state = 'waiting'
            batch.attempt = args.attempt
            batch.started = false
            batch.indexes = new Set(indexes)
            batch.stopped = false
            importPlanning = true
            try { await importQueue.save(batch) }
            finally { importPlanning = false }
            if (batch.stopped || batch !== importBatch) return reply({ error: '导入已取消' })
            batch.expires = Date.now() + 1800000
            batch.approved = true
            return reply({ data: { ok: true } })
          }
          if (batch.attempt !== args.attempt || !batch.approved || batch.stopped || batch.expires < Date.now()) return reply({ error: '请先确认导入清单' })
          batch.started = true
          await importQueue.start(batch, batch.indexes)
          return reply({ data: importQueue.snapshot(batch) })
        }
        if (op === 'review') {
          const job = await jobs.status(args.id)
          const review = job?.report?.review
          const pages = Array.isArray(review) ? job.path === args.path && review : review?.[args.path]
          if (!job || args.id !== job.id || !Array.isArray(pages) || !pages.includes(args.page)) return reply({ error: '请重新读取任务' })
          const worker = await getWorker()
          const frame = await worker.request('kb_render', { path: args.path, revision: job.report.revisions?.[args.path] || job.revision || args.revision, page: args.page, mode: 'original' }, request.signal)
          if (!frame.image) return reply({ error: '无法显示原页' })
          const header = Buffer.from(frame.image.slice(0, 32), 'base64')
          const ratio = header.length >= 24 ? header.readUInt32BE(16) / header.readUInt32BE(20) : 1
          return reply({ data: { path: args.path, page: args.page, image: frame.image, suspects: frame.suspects, ratio,
            revision: frame.revision || job.revision, pages: frame.pages || job.report.pages, reviewPages: pages, reviewJobId:job.reviewJobId || job.id,
            text: frame.text, source: frame.source, editable:frame.review === true && !frame.blank && /[.]pdf$/i.test(args.path), issue: frame.source==='manual' ? '' : frame.issue || job.report.issues?.[args.page], localPDF: job.path === args.path && /[.]pdf$/i.test(args.path) && (planned || ['auto','local'].includes(config.parser) && job.report.engine === 'local') } })
        }
        if (op === 'cancel') {
          jobs.cancel(args.id)
          return reply(await status())
        }
        if (op === 'upload') {
          const worker = await getWorker()
          const send = params => worker.request('kb_upload', params, request.signal)
          if (args.mode === 'start') {
            if (upload && upload.expires > Date.now()) return reply({ error: '正在导入文件' })
            if (typeof args.name !== 'string' || !Number.isSafeInteger(args.size) || args.size < 1 || args.size > 128 * 1024 * 1024) return reply({ error: '文件无效或超过 128 MB' })
            const batch = args.batch && importBatch
            const item = batch?.entries[args.index]
            if (args.batch && (!batch || batch.id !== args.batch || !batch.approved || batch.stopped || batch.expires < Date.now() || !Number.isInteger(args.index) || !item || !batch.indexes.has(args.index) || item.state !== 'waiting' || item.path !== args.name || item.size !== args.size)) return reply({ error: '文件与已确认的导入清单不一致' })
            if (organizing || documents.busy() || importPlanning || !batch && importing() || jobs.snapshot()?.state === '进行中') return reply({ error: '请等待当前任务完成' })
            if (batch) batch.expires = Date.now() + 1800000
            if (item?.saving) await item.saving
            if (batch?.stopped || batch && !batch.approved) return reply({ error: '导入已取消' })
            if (item?.saved) return reply({ data: { saved: item.saved } })
            const entry = upload = { expires: Date.now() + 300000, batch, item }
            try {
              const result = await send({ mode: 'start', path: args.name, size: args.size })
              if (request.signal.aborted || batch?.stopped || batch && (!batch.approved || importBatch !== batch)) {
                if (result.id) await worker.request('kb_upload', { mode: 'cancel', key: result.id }, undefined, 5000)
                throw new Error('导入已取消')
              }
              if (result.exists) {
                if (item) Object.assign(item, { state: 'existing', reason: '目标文件已存在' })
                upload = undefined; return reply({ data: result })
              }
              entry.id = result.id
              return reply({ data: result })
            } catch (err) { if (upload === entry) upload = undefined; throw err }
          }
          if (!upload?.id || upload.id !== args.id || upload.expires < Date.now()) return reply({ error: '请重新选择文件' })
          const entry = upload
          const key = entry.id
          try {
            if (args.mode === 'append') {
              if (entry.batch?.stopped) return reply({ error: '导入已取消' })
              if (typeof args.data !== 'string' || args.data.length > 350000 || !Number.isSafeInteger(args.offset)) throw new Error('文件分段无效')
              const result = await send({ mode: 'append', key, offset: args.offset, data: args.data })
              entry.expires = Date.now() + 300000
              if (entry.batch) entry.batch.expires = Date.now() + 1800000
              return reply({ data: result })
            }
            if (args.mode === 'finish') {
              // 即使浏览器在回执前断开，也记录已保存的原件，重试时只需继续解析。
              const saving = worker.request('kb_upload', { mode: 'finish', key, revision: args.revision }, undefined, 30000).then(async result => {
                if (entry.item && !result.exists) {
                  entry.item.saved = result
                  await importQueue.saveItem(entry.batch, entry.item).catch(() => { entry.batch.warning = '原件已保存，队列状态未保存' })
                }
                if (entry.item && result.exists) {
                  Object.assign(entry.item, { state: 'existing', reason: '目标文件已存在' })
                  await importQueue.saveItem(entry.batch, entry.item).catch(() => {})
                }
                return result
              })
              if (entry.item) entry.item.saving = saving
              const result = await saving
              return reply({ data: result })
            }
            return reply({ data: await send({ mode: 'cancel', key }) })
          } catch (err) {
            if (upload === entry) upload = undefined
            try { await worker.request('kb_upload', { mode: 'cancel', key }, undefined, 5000) } catch {}
            if (err.message === '文件分段无效') return reply({ error: err.message })
            throw err
          } finally {
            if (args.mode === 'finish' && entry.item) entry.item.saving = undefined
            if (args.mode !== 'append' && upload === entry) upload = undefined
          }
        }
        if (consent && ['suggestions','organize'].includes(op)) {
          const worker = await getWorker()
          if (busy() || jobs.snapshot()?.state === '进行中') return reply({ error: '请等待同库任务完成' })
          // 已确认的整理在当前实例内完成，页面断开时仍等待写入结算。
          const pending = op === 'suggestions' ? pendingSuggestions : pendingMove
          if (!pending || pending.token !== consent || pending.expires < Date.now()) return reply({ error: '请重新预览' })
          if (op === 'suggestions') pendingSuggestions = undefined
          else pendingMove = undefined
          organizing = applyOrganization(worker, pending)
          try { return reply({ data: await organizing }) } finally { organizing = undefined }
        }
        if (op === 'suggestions') {
          const worker = await getWorker()
          const run = (name, params) => worker.request(name, params, request.signal)
          const result = await run('kb_suggest', {})
          const items = result.items || []
          if (!args.ids) {
            const history = await run('kb_record', { mode: 'get', key: historyKey })
            return reply({ data: { items, history: Array.isArray(history) ? history : [] } })
          }
          if (!Array.isArray(args.ids) || !args.ids.length || args.ids.length > 100) return reply({ error: '请选择整理项' })
          const chosen = items.filter(item => args.ids.includes(item.id))
          if (chosen.length !== args.ids.length) return reply({ error: '资料已更新，请重新预览' })
          const token = randomUUID()
          pendingSuggestions = { items: chosen, token, expires: Date.now() + 60000 }
          return reply({ token, targets: chosen.map(item => item.kind + ' · ' + item.path + '\n' + item.before + ' → ' + item.after) })
        }
        if (op === 'organize') {
          const worker = await getWorker()
          const moves = args.moves
          check('kb_update', { mode: 'move', moves })
          if (moves.some(m => !m.from.startsWith('Inbox/') || m.to !== '归档/' + m.from.slice(6))) return reply({ error: '请选择收件箱笔记' })
          await worker.request('kb_update', { mode: 'move', moves, confirm: false }, request.signal)
          const token = randomUUID()
          pendingMove = { token, moves, expires: Date.now() + 60000 }
          return reply({ token, targets: moves.map(m => m.from + ' → ' + m.to) })
        }
        const transcript = op === 'retryPDF' && args.transcript === true
        const parseConfig = transcript ? { ...config, parser:'vlm', recognitionScope:'all', parseAll:true, splitDelivery:true, offlineOcr:'off' } : config
        if (op === 'retryPDF') {
          if (typeof args.path !== 'string' || typeof args.id !== 'string') return reply({error:'任务无效'})
          const job = await jobs.status(args.id)
          const revision = job?.path === args.path ? job.revision : job?.report?.revisions?.[args.path]
          const pages = job?.path === args.path ? job.report?.review : job?.report?.review?.[args.path]
          if (!revision || !/[.]pdf$/i.test(args.path) || (!transcript && (job.path !== args.path || !planned && (!['local','auto'].includes(config.parser) || job.report?.engine !== 'local')))) return reply({ error: '请重新打开 PDF 任务' })
          if (args.page !== undefined && (!Array.isArray(pages) || !pages.includes(args.page))) return reply({ error: '页码已失效' })
          args.revision = revision
          delete args.id
          op = 'kb_import'
          check(op, { path: args.path, revision: args.revision }, true)
          if (Object.keys(args).some(k => !['page','revision','path'].includes(k) && !(transcript && k === 'transcript'))) return reply({ error: '重试参数无效' })
          if (args.page !== undefined && (!Number.isSafeInteger(args.page) || args.page < 1)) return reply({ error: '页码无效' })
          if (!args.page) args.refresh = true
        } else if (!['kb_search','kb_read','kb_inspect','kb_save','kb_update','kb_reindex','kb_import'].includes(op)) return reply({ error: '操作无效' })
        if (payload.op !== 'retryPDF') check(op, args, true)
        if (op === 'kb_inspect' && args.jobId) {
          return reply({ data: await jobs.status(args.jobId) })
        }
        const tracked = op === 'kb_import' || op === 'kb_reindex'
        const note = op === 'kb_save' || op === 'kb_update'
        if (note && (!args.content || !args.path?.toLowerCase().endsWith('.md') || (op === 'kb_update' && args.mode !== 'replace'))) return reply({ error: '请填写 Markdown 笔记及正文' })
        if ((tracked || note) && busy()) return reply({ error: '请等待批量导入完成' })
        if ((tracked || note) && jobs.snapshot()?.state === '进行中') {
          const active = jobs.snapshot()
          return !consent && op === 'kb_reindex' && active.method === op && active.mode === args.mode ? reply(await status()) : reply({ error: '已有任务进行中' })
        }
        const channels = routeNames(parseConfig, op, args)
        const targets = note ? [(op === 'kb_save' ? '新建笔记 · ' : '替换笔记 · ') + args.path] : []
        let info, selected
        if (op === 'kb_import') {
          if (args.supplement && !(config.parser === 'smart' && config.imageUnderstanding)) return reply({error:'请先在智能解析中开启图片分离与智能理解'})
          if (!transcript && !planned && usesVision(config, args.path)) return reply({ error: '原件已保留，请在会话中使用视觉模型导入' })
          if (transcript) targets.push('VLM 全文转录 · 按阅读顺序提取文字和字段值，不重建表格。成功后更新所选页的索引，原件保持不变。')
          targets.unshift((args.figure ? '重新理解图片' : args.supplement ? '补充图片理解' : args.page ? '仅重新识别第 ' + args.page + ' 页' : args.refresh ? '重新解析全部页面' : '继续处理未完成或待复核页') + ' · ' + args.path + ' · 使用库内原件，无需重传')
        }
        if (op === 'kb_reindex') targets.unshift(args.mode === 'rollback' ? '回退索引' : '重建索引')
        if (targets.length || channels.length) {
          const signature = JSON.stringify({ op, args, targets, channels })
          if (!consent) {
            const token = randomUUID()
            if (tracked) {
              const worker = await getWorker()
              const preview = await estimate(parseConfig, op, args, (method, params) => worker.request(method, params, request.signal))
              info = preview.info
              targets.push(...preview.lines)
              if ((planned || transcript) && op === 'kb_import' && usesVision(parseConfig, args.path)) {
                selected = await createParsePlan(host, parseConfig, args, info, (op,a) => worker.request(op,a,request.signal), request.signal)
                targets.push(...(selected.summary || [selected.reason]))
              }
            }
            const context = ['知识库 · ' + config.root, ...targets]
            pendingRequest = { token, signature, info, selected, context, index: 1, expires: Date.now() + 60000 }
            return reply({ targets: context.concat(channels.slice(0, 1)), token })
          }
          const pending = pendingRequest
          pendingRequest = undefined
          if (!pending || pending.token !== consent || pending.signature !== signature || pending.expires < Date.now()) return reply({ error: '请重新确认' })
          if (pending.index < channels.length) {
            const token = randomUUID()
            const channel = channels[pending.index++]
            pendingRequest = { ...pending, token }
            return reply({ targets: [...pending.context, channel], nextChannel: true, token })
          }
          info = pending.info
          selected = pending.selected
        }
        if (note) return reply({ data: await jobs.start(op, args, { documents: 1 }) })
        if (tracked) {
          if (op === 'kb_import') args.revision = info.revision
          jobs.start(op, args, info, selected ? { selected } : undefined).catch(() => {})
          return reply(await status())
        }
        const worker = await getWorker()
        return reply({ data: await worker.request(op, args, request.signal) })
      } catch (err) {
        if (err.code === 'PDF_PASSWORD' || err instanceof ProgramError) return reply({ error: err.message })
        if (/^(请选择支持图片的模型(?:，指定模型不可用)?|全文转录[^\n]{1,85}|无法确认识别范围|当前页不需要识别|文档版本已变化)$/.test(err.message)) return reply({ error:err.message })
        if (err.message.startsWith('索引空间不足') || err.message.startsWith('响应过大')) return reply({ error: err.message })
        if (err.message === '版本冲突，请重新读取') return reply({ error: '文件已存在或版本冲突' })
        if (op === 'render') return reply({ error: '页图不可用，请检查本地解析组件或打开原件' })
        if (op === 'original') return reply({ error: '请检查原件格式和大小，预览上限 128 MiB' })
        return reply({ error: '请检查文件、服务配置和知识库目录' })
      }
    },
  }
}
