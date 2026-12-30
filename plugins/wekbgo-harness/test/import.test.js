import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { runInNewContext } from 'node:vm'
import { webcrypto } from 'node:crypto'
import { managementRoute } from '../lib/management.js'
import { defaults } from '../lib/config.js'

const source = readFileSync(new URL('../bin/client.js', import.meta.url), 'utf8').split('// DSH 的 Web 客户端')[0]
const { createImportQueue, collectImportFiles } = runInNewContext(source + ';({createImportQueue,collectImportFiles})', {
  crypto: webcrypto, Uint8Array, AbortController, AbortSignal, File, btoa, setTimeout,
})
const tick = () => new Promise(resolve => setImmediate(resolve))
async function settle(queue, state) {
  for (let i = 0; i < 100 && state().phase === 'parsing'; i++) { await tick(); await queue.refresh() }
  assert.equal(state().phase, 'done')
}
const file = (path, content = '# 内容') => {
  const item = new File([content], path.split('/').pop())
  Object.defineProperty(item, 'webkitRelativePath', { value: path })
  return item
}

function fixture(config = {}, intercept) {
  const calls = [], records = new Map(), uploads = new Map(), saved = new Map()
  let serial = 0
  const worker = { async request(op, args, signal) {
    calls.push({ op, ...args })
    signal?.throwIfAborted()
    const override = await intercept?.(op, args, signal)
    if (override !== undefined) return override
    if (op === 'kb_record') {
      if (args.mode === 'put') records.set(args.key, structuredClone(args.record))
      if (args.mode === 'remove') records.delete(args.key)
      return records.get(args.key) || null
    }
    if (op === 'kb_preflight') return { size: 20, pages: 1, selected: 1, revision: args.revision }
    if (op === 'kb_import') return { indexed: true, pages: 1 }
    if (op === 'kb_upload') {
      if (args.mode === 'plan') return { entries: args.files.map(item => ({ ...item, state: item.path.endsWith('.exe') ? 'skipped' : 'waiting', reason: '' })) }
      if (args.mode === 'start') {
        if (saved.has(args.path)) return { exists: true }
        const id = 'upload-' + ++serial; uploads.set(id, args.path); return { id }
      }
      if (args.mode === 'finish') {
        const path = uploads.get(args.key)
        const result = { path: '资料/' + path, revision: args.revision }
        saved.set(path, result); uploads.delete(args.key); return result
      }
      if (args.mode === 'cancel') uploads.delete(args.key)
      return true
    }
    throw new Error('未模拟 ' + op)
  } }
  const createRoute = () => managementRoute({ ...defaults, ...config }, async () => worker)
  let route = createRoute()
  let session
  async function raw(op, args = {}, options = {}) {
    const response = await route.fetch(new Request('http://localhost/api/wekbgo-harness', {
      method: 'POST', headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ op, args, consent: options.consent, session: options.session ?? session }), signal: options.signal,
    }))
    return response.json()
  }
  async function request(op, args, signal) {
    const result = await raw(op, args, { signal })
    signal?.throwIfAborted()
    if (result.error) throw new Error(result.error)
    return result.data ?? result
  }
  return { calls, saved, uploads, raw, request, async restart() { route = createRoute(); await this.init() }, async init() { session = (await raw('status')).instance } }
}

test('清单只读、一次确认绑定文件路径与大小，换库会话不能上传', async () => {
  const api = fixture({ embeddingProvider: 'openai', embeddingUrl: 'https://example.org' })
  await api.init()
  const plan = await api.request('importPlan', { files: [{ path: '手册/a.md', size: 6 }, { path: 'a.exe', size: 1 }] })
  assert.equal(plan.entries[1].state, 'skipped')
  assert.equal(plan.channels.length, 1)
  assert.ok(api.calls.every(call => call.op === 'kb_record' || call.mode === 'plan'))
  const args = { mode: 'start', name: '手册/a.md', size: 6, batch: plan.id, index: 0 }
  assert.match((await api.raw('upload', args)).error, /清单/)
  await api.request('importApprove', { batch: plan.id })
  assert.match((await api.raw('upload', { ...args, name: '别处/a.md' })).error, /清单/)
  assert.match((await api.raw('upload', args, { session: 'old' })).error, /设置已更改/)
  assert.match((await api.raw('importPlan', { files: [{ path: 'b.md', size: 1 }] })).error, /等待/)
  await api.request('upload', args)
  await api.request('importCancel', { batch: plan.id })
  assert.equal(api.uploads.size, 0)
  assert.match((await api.raw('upload', args)).error, /清单/)
})

test('批量串行导入、单项失败后继续，重试只解析已保存原件', async () => {
  let fail = true
  const api = fixture({}, (op, args) => {
    if (op === 'kb_import' && args.path.endsWith('甲.md') && fail) { fail = false; throw new Error('测试失败') }
  })
  await api.init()
  let state
  const queue = createImportQueue({ request: api.request, signal: new AbortController().signal, change: value => { state = value }, wait: tick })
  await queue.prepare([file('目录/甲.md'), file('目录/乙.md'), file('a.exe')])
  assert.equal(state.phase, 'ready')
  assert.equal(api.saved.size, 0)
  await queue.start()
  await settle(queue, () => state)
  assert.ok(api.calls.findLastIndex(call => call.mode === 'finish') < api.calls.findIndex(call => call.op === 'kb_import'))
  assert.deepEqual(Array.from(state.rows, row => row.state), ['failed', 'done', 'skipped'])
  assert.equal(api.saved.size, 2)
  assert.equal(api.calls.filter(call => call.mode === 'start').length, 2)
  await queue.start(true)
  await settle(queue, () => state)
  assert.deepEqual(Array.from(state.rows, row => row.state), ['done', 'done', 'skipped'])
  assert.equal(api.calls.filter(call => call.mode === 'start').length, 2)
  assert.equal(api.calls.filter(call => call.op === 'kb_import').length, 3)
})

test('上传完成回执丢失后可复用原件继续解析', async () => {
  const api = fixture(); await api.init()
  let loseReply = true, state
  const queue = createImportQueue({ signal: new AbortController().signal, change: value => { state = value }, wait: tick,
    request: async (op, args, signal) => {
      const result = await api.request(op, args, signal)
      if (op === 'upload' && args.mode === 'finish' && loseReply) { loseReply = false; throw new Error('回执丢失') }
      return result
    },
  })
  await queue.prepare([file('目录/原件.md')]); await queue.start()
  await settle(queue, () => state)
  assert.equal(state.rows[0].state, 'done')
  assert.equal(api.calls.filter(call => call.mode === 'start').length, 1)
  assert.equal(api.calls.filter(call => call.op === 'kb_import').length, 1)
})

test('取消正在解析的文件并停止剩余队列，重试保留的原件', async () => {
  let entered, cancelOnce = true
  const started = new Promise(resolve => { entered = resolve })
  const api = fixture({}, (op, args, signal) => {
    if (op !== 'kb_import' || !cancelOnce) return
    cancelOnce = false; entered()
    return new Promise((resolve, reject) => signal.addEventListener('abort', () => reject(signal.reason), { once: true }))
  })
  await api.init()
  let state
  const queue = createImportQueue({ request: api.request, signal: new AbortController().signal, change: value => { state = value }, wait: tick })
  await queue.prepare([file('一.md'), file('二.md')])
  await queue.start(); await started
  assert.equal(api.saved.size, 2)
  assert.equal(state.phase, 'parsing')
  await queue.refresh(); await queue.refresh()
  assert.deepEqual(Array.from(state.rows, row => row.state), ['running', 'queued'])
  await queue.cancel(); await settle(queue, () => state)
  assert.deepEqual(Array.from(state.rows, row => row.state), ['cancelled', 'cancelled'])
  await api.restart()
  const reopened = createImportQueue({ request: api.request, signal: new AbortController().signal, change: value => { state = value } })
  await reopened.refresh(); await reopened.start(true); await settle(reopened, () => state)
  assert.deepEqual(Array.from(state.rows, row => row.state), ['done', 'done'])
  assert.equal(api.calls.filter(call => call.mode === 'start').length, 2)
})

test('丢失任务状态明确失败，重试确认失败更新原因，清空结果释放文件', async () => {
  let state, rejectApproval = false
  const request = async (op, args) => {
    if (op === 'importPlan') return { id: 'batch', channels: [], entries: args.files.map(row => ({ ...row, state: 'waiting' })) }
    if (op === 'importApprove' && rejectApproval) throw new Error('清单已过期')
    if (op === 'upload') return args.mode === 'start' ? { id: 'upload' } : args.mode === 'finish' ? { path: '资料/a.md' } : true
    if (op === 'importStart') return null
    return {}
  }
  const queue = createImportQueue({ request, signal: new AbortController().signal, change: value => { state = value }, wait: tick })
  await queue.prepare([file('a.md')]); await queue.start()
  assert.equal(state.rows[0].state, 'failed')
  assert.match(state.rows[0].reason, /状态不可用/)
  rejectApproval = true; await queue.start(true)
  assert.match(state.rows[0].reason, /过期/)
  queue.dismiss(); assert.equal(state.phase, 'idle'); assert.equal(state.rows.length, 0)
})

test('重启后可继续解析已保存但尚未入队的文件', async () => {
  const api = fixture(); await api.init()
  const plan = await api.request('importPlan', { files: [{ path: '目录/待解析.md', size: 12 }] })
  await api.request('importApprove', { batch: plan.id, indexes: [0] })
  const started = await api.request('upload', { mode: 'start', name: '目录/待解析.md', size: 12, batch: plan.id, index: 0 })
  await api.request('upload', { mode: 'append', id: started.id, offset: 0, data: btoa('# queued') })
  const revision = 'a'.repeat(64)
  await api.request('upload', { mode: 'finish', id: started.id, revision })
  await api.restart()
  let state
  const queue = createImportQueue({ request: api.request, signal: new AbortController().signal, change: value => { state = value } })
  await queue.refresh()
  assert.equal(state.phase, 'done')
  assert.equal(state.rows[0].state, 'interrupted')
  assert.equal(state.rows[0].saved.revision, revision)
  await queue.retry(0)
  await settle(queue, () => state)
  assert.equal(state.rows[0].state, 'done')
  assert.equal(api.calls.filter(call => call.op === 'kb_import').length, 1)
  assert.equal(api.calls.filter(call => call.mode === 'start').length, 1)
})

test('上传中取消会持久化任务结束状态，关闭结果会清除恢复记录', async () => {
  const api = fixture(); await api.init()
  const plan = await api.request('importPlan', { files: [{ path: '目录/未完成.md', size: 12 }] })
  await api.request('importApprove', { batch: plan.id, indexes: [0] })
  const started = await api.request('upload', { mode: 'start', name: '目录/未完成.md', size: 12, batch: plan.id, index: 0 })
  await api.request('upload', { mode: 'append', id: started.id, offset: 0, data: btoa('# incomplete') })
  await api.request('importCancel', { batch: plan.id, uploadOnly: true })
  assert.equal((await api.request('importState')).entries[0].state, 'cancelled')
  await api.request('importDismiss', { batch: plan.id })
  await api.restart()
  assert.equal((await api.request('importState')).id, undefined)
})

test('清单过期后无法确认，元数据超量在读取文件前拒绝', async () => {
  const api = fixture(); await api.init()
  const plan = await api.request('importPlan', { files: [{ path: 'a.md', size: 1 }] })
  const now = Date.now
  Date.now = () => now() + 1800001
  try { assert.match((await api.raw('importApprove', { batch: plan.id })).error, /过期/) } finally { Date.now = now }
  const queue = createImportQueue({ request: api.request, signal: new AbortController().signal, change() {} })
  await assert.rejects(queue.prepare(Array(10001).fill(file('a.md'))), /10000/)
})

test('一万项清单分段预检且跨分段去重', async () => {
  const api = fixture(); await api.init()
  const files = Array.from({ length: 10000 }, (_, i) => ({ path: '目录/文件' + i + '.md', size: 10 }))
  files[9999] = files[0]
  const plan = await api.request('importPlan', { files })
  assert.equal(plan.entries.length, 10000)
  assert.equal(plan.entries[9999].state, 'skipped')
  assert.match(plan.entries[9999].reason, /重复/)
  assert.equal(api.calls.filter(call => call.mode === 'plan').length, 40)
})

test('拖拽目录读取所有分页，保留层级、隐藏项和读取失败报告，兼容混合条目', async () => {
  const leaf = name => ({ name, isFile: true, file: resolve => resolve(file(name)) })
  const folder = (name, pages) => ({ name, isDirectory: true, createReader: () => ({ readEntries: resolve => resolve(pages.shift() || []) }) })
  const root = folder('资料包', [[leaf('a.md')], [folder('子目录', [[leaf('a.md'), leaf('.隐藏')]])], [{ name: '不可读', isFile: true, file: (_, reject) => reject(new Error()) }]])
  const result = await collectImportFiles({ dataTransfer: { items: [{ webkitGetAsEntry: () => root }, { getAsFile: () => file('额外.md') }] } })
  assert.deepEqual(Array.from(result.files, item => item.webkitRelativePath || item.name), ['资料包/a.md', '资料包/子目录/a.md', '资料包/子目录/.隐藏', '额外.md'])
  assert.equal(result.skipped[0].path, '资料包/不可读')
  const fallback = await collectImportFiles({ dataTransfer: { files: [file('纯文件.md')] } })
  assert.equal(fallback.files[0].name, '纯文件.md')
})

test('确认与启动丢失回执，复用同一次提交且只解析一次', async () => {
  const api = fixture(); await api.init()
  const lost = new Set(['importApprove', 'importStart'])
  let state
  const queue = createImportQueue({ signal: new AbortController().signal, change: value => { state = value },
    async request(op, args, signal) {
      const result = await api.request(op, args, signal)
      if (lost.delete(op)) throw new TypeError('断开')
      return result
    },
  })
  await queue.prepare([file('样例.md')]); await queue.start()
  await settle(queue, () => state)
  assert.equal(state.rows[0].state, 'done')
  assert.equal(lost.size, 0)
  assert.equal(api.calls.filter(call => call.op === 'kb_import').length, 1)
  assert.equal(api.calls.filter(call => call.mode === 'finish').length, 1)
})

test('离页只继续解析已保存部分，清理未完成分片，重复通知无副作用', async () => {
  const api = fixture(); await api.init()
  const files = ['甲.md', '乙.md'].map(path => ({ path, size: 3 }))
  const { id: batch } = await api.request('importPlan', { files })
  await api.request('importApprove', { batch, attempt: 'first' })
  const start = index => api.request('upload', { mode: 'start', name: files[index].path, size: 3, batch, index })
  const { id } = await start(0)
  await api.request('upload', { mode: 'append', id, offset: 0, data: btoa('abc') })
  await api.request('upload', { mode: 'finish', id, revision: 'a'.repeat(64) })
  await start(1)
  let state
  const queue = createImportQueue({ request: api.request, signal: new AbortController().signal, change: value => { state = value } })
  await queue.refresh()
  assert.equal(state.phase, 'pending')
  for (let i = 0; i < 2; i++) await api.request('importCancel', { batch, uploadOnly: true, leave: true })
  await queue.refresh(); await settle(queue, () => state)
  assert.deepEqual(Array.from(state.rows, row => row.state), ['done', 'interrupted'])
  assert.equal(api.uploads.size, 0)
  assert.equal(api.calls.filter(call => call.op === 'kb_import').length, 1)
  await api.restart()
  const restored = await api.request('importState')
  assert.deepEqual(restored.entries.map(row => row.state), ['done', 'interrupted'])
})

test('预检跨页双向检测文件和目录冲突', async () => {
  for (const names of [['a.md','a.md/b.md'], ['a.md/b.md','a.md']]) {
    const api = fixture(); await api.init()
    const files = Array.from({ length: 251 }, (_, i) => ({ path: i === 0 ? names[0] : i === 250 ? names[1] : i + '.md', size: 1 }))
    const plan = await api.request('importPlan', { files })
    assert.equal(plan.entries[0].state, 'waiting')
    assert.equal(plan.entries[250].state, 'skipped')
  }
})

test('关闭结果并重启后，按版本找到较早的待复核文件，不能借另一任务读取页面', async () => {
  const api = fixture({}, (op, args) => {
    if (op === 'kb_import' && args.path.endsWith('.pdf')) return { indexed:false, review:[1] }
    if (op === 'kb_list') return args.jobs
    if (op === 'kb_render') return { image:'aW1hZ2U=' }
  })
  await api.init()
  let state
  const queue = createImportQueue({ request: api.request, signal: new AbortController().signal, change: value => { state = value } })
  await queue.prepare([file('泵.pdf'),file('检查.md')]); await queue.start(); await settle(queue, () => state)
  const { id: batch, entries } = await api.request('importState')
  await api.request('importDismiss', { batch })
  await api.restart()
  const path = '资料/泵.pdf'
  const jobs = await api.request('kb_list', {})
  assert.equal(jobs[path].id, entries[0].jobId)
  assert.equal(jobs[path].state, '待复核')
  assert.equal((await api.request('review', { path, id:jobs[path].id, page:1 })).image, 'aW1hZ2U=')
  assert.ok((await api.raw('review', { path, id:entries[1].jobId, page:1 })).error)
})

test('文件批处理绑定实例及清单，部分冲突不中止后续操作，明确取消停止余项', async () => {
  const barrier = Promise.withResolvers(), entered = Promise.withResolvers()
  const api = fixture({}, async (op, args) => {
    if (op !== 'kb_file') return
    if (args.confirm && args.path === '1.md') throw new Error('版本冲突')
    if (args.confirm && args.path === '2.md') { entered.resolve(); await barrier.promise }
    return { revision: 'b'.repeat(64) }
  })
  await api.init()
  const args = { mode:'trash', files:['1.md','2.md','3.md'].map(path => ({ path })) }
  const first = await api.raw('documents', args)
  await api.restart()
  assert.ok((await api.raw('documents',args,{ consent:first.token })).error)
  const { token: consent } = await api.raw('documents', args)
  assert.ok((await api.raw('documents',{...args, files:args.files.slice(1)}, { consent })).error)
  const { data } = await api.raw('documents', args, { consent })
  await entered.promise
  assert.match((await api.raw('importPlan', { files:[{ path:'4.md',size:1 }] })).error, /等待/)
  await api.request('stopDocuments',{ id:data.id }); barrier.resolve()
  await tick()
  const result = await api.request('documentStatus')
  assert.equal(result.running, false)
  assert.match(result.rows[0].state, /失败/)
  assert.deepEqual(result.rows.slice(1).map(r => r.state), ['已完成','已取消'])
  assert.ok((await api.raw('documents', args, { consent })).error)
  await api.restart()
  assert.deepEqual(await api.request('documentStatus'), result)
})

test('笔记写入确认与内容绑定，原件已存但索引失败时保留提示', async () => {
  const api = fixture({}, op => op === 'kb_save' ? { revision:'v', indexed:false, warning:'已保存，索引未更新' } : undefined)
  await api.init()
  const args = { path:'Inbox/新.md',content:'原文' }
  const preview = await api.raw('kb_save',args)
  assert.ok((await api.raw('kb_save',{...args,content:'其他'}, { consent:preview.token })).error)
  const { token:consent } = await api.raw('kb_save',args)
  const response = await api.raw('kb_save',args,{ consent })
  assert.match(response.data.warning,/已保存/)
  assert.equal(api.calls.filter(row => row.op === 'kb_save').length,1)
  assert.ok((await api.raw('kb_save',args,{ consent })).error)
})

test('人工校正绑定任务及版本，跳过进度可撤销，正文不写入任务记录', async () => {
  const api = fixture({}, (op, args) => {
    if (op === 'kb_import') return {indexed:true,pages:3,review:args.correction?[1]:[1,2]}
    if (op === 'kb_render') return {image:'aW1hZ2U=',review:true}
  })
  await api.init()
  let state
  const queue = createImportQueue({ request:api.request, signal:new AbortController().signal, change:v=>{state=v} })
  await queue.prepare([file('泵.pdf')]); await queue.start(); await settle(queue,()=>state)
  const {id:jobId,path,revision} = await api.request('status')
  const mark = {path,revision,jobId,page:1}
  await api.request('reviewMarks',{...mark,mode:'跳过'})
  const data = {...mark,page:2,previous:'',content:'人工录入的正文'}
  for (const bad of [{page:3},{revision:'1'.repeat(64)},{jobId:crypto.randomUUID()},{content:' '},{content:'字'.repeat(20001)}]) {
    assert.ok((await api.raw('saveCorrection',{...data,...bad})).error)
  }
  assert.ok((await api.raw('saveCorrection',data,{session:'other'})).error)
  const task = await api.request('saveCorrection',data)
  assert.equal(task.calls,0)
  assert.equal(task.reviewJobId,jobId)
  assert.equal(api.calls.filter(row=>row.op==='kb_import' && row.correction).length,1)
  assert.ok(!JSON.stringify(api.calls.filter(row=>row.op==='kb_record')).includes(data.content))
  await api.restart()
  const frame = await api.request('review',{path,id:task.id,page:1})
  assert.equal(frame.reviewJobId,jobId)
  assert.equal(frame.editable,true)
  assert.equal((await api.request('reviewMarks',{...mark,mode:'查看'})).marks[1],'跳过')
  assert.equal((await api.request('reviewMarks',{...mark,mode:'撤销'})).marks[1],'查看')
})

test('人工修改图片只确认远程向量化，授权不可换内容或重复使用', async () => {
  const api = fixture({parser:'smart',embeddingProvider:'openai',embeddingUrl:'https://example.org/v1'})
  await api.init()
  const data = {path:'资料/泵.pdf',revision:'1'.repeat(64),page:1,figure:'p1-f1',asset:'2'.repeat(64),status:'review',previous:'',content:'蓝色水泵'}
  const first = await api.raw('saveCorrection',data)
  assert.equal(first.targets.length,2)
  assert.match(first.targets[1],/向量化资料正文/)
  assert.ok((await api.raw('saveCorrection',{...data,content:'已更改'},{consent:first.token})).error)
  assert.ok(!api.calls.some(row=>row.op==='kb_import'))
  const {token:consent} = await api.raw('saveCorrection',data)
  const response = await api.raw('saveCorrection',data,{consent})
  assert.equal(response.data.calls,0)
  assert.ok((await api.raw('saveCorrection',data,{consent})).error)
  assert.equal(api.calls.filter(row=>row.op==='kb_import').length,1)
})
