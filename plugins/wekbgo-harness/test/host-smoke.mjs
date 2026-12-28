// ELECTRON_RUN_AS_NODE=1 时从安装目录读取 DSH 自带的工具定义，无需写入用户 profile。
import { registerHooks } from 'node:module'
import { dirname, join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { mkdtemp, readdir, rm, mkdir, writeFile } from 'node:fs/promises'
import assert from 'node:assert/strict'
import { startWorker } from '../lib/worker.js'
import { defaults, environment } from '../lib/config.js'

if (process.versions.electron) {
  const anchor = join(dirname(process.execPath), 'resources', 'app.asar', 'dsh', 'package.json')
  registerHooks({ resolve(spec, ctx, next) {
    if (spec.startsWith('@deepseek-ai/')) return next(spec, { ...ctx, parentURL: pathToFileURL(anchor).href })
    return next(spec, ctx)
  } })
}
const { apply, Config } = await import('../lib/index.js')
let tools, context
const agents = new Map()
const events = new Map()
const root = await mkdtemp(join(import.meta.dirname, 'vault-'))
const other = await mkdtemp(join(import.meta.dirname, 'vault-'))
let route
let dispose, skills, approval = 'rejected'
const host = {
  connection: { fetch: { register(value) { route = value } } },
  on: (name, fn) => events.set(name, fn),
  tools: { include: registry => { tools = registry } },
  agents: { get: id => agents.get(id), list: () => agents.values() },
  sessions: { get: id => agents.get(id)?.session },
  systemPrompt: { context: item => { context = item }, getContextOrder: () => 1 },
  skills: { registerProvider: fn => { skills = fn() } },
  effect: fn => { dispose = fn() },
  inject: (inject, fn) => fn(host),
  get: key => key === 'approval' ? { request: async () => approval } : host[key],
}
try {
  // 关闭时未完成的分片需要由原生进程清理，下一次打开应能直接复用同一目录。
  const env = await environment({}, { ...defaults, root })
  const bad = join(root, '.bad')
  await mkdir(join(bad, '.wekbgo'), { recursive: true })
  const file = join(bad, '.wekbgo', 'index.sqlite')
  await writeFile(file, 'invalid sqlite database')
  await assert.rejects(startWorker({ ...env, WEKBGO_ROOT: bad }), /知识库初始化失败（12）/)
  await assert.rejects(startWorker({ ...env, WEKBGO_ROOT: file }), /知识库初始化失败（11）/)
  for (let n = 0; n < 3; n++) {
    const worker = await startWorker(env)
    try {
      const { id } = await worker.request('kb_upload', { mode: 'start', path: '上传.txt', size: 10 })
      await worker.request('kb_upload', { mode: 'append', key: id, offset: 0, data: 'YQ==' })
    } finally { await worker.dispose() }
    assert.equal(worker.child.exitCode, 0)
    assert.ok(!(await readdir(join(root, '.wekbgo'))).some(file => file.startsWith('upload-')))
  }
  apply(host, Config({ root, libraries: [{ name: '甲库', root }, { name: '乙库', root: other }] }))
  assert.equal(tools.getAll().length, 8)
  const { candidates } = await skills.list()
  assert.equal(candidates.length, 2)
  for (const item of candidates) assert.ok((await skills.get(item)).content.length > 100)
  const agent = { session: { id: 'chat-A' }, runMaintenance: fn => fn() }
  const otherAgent = { session: { id: 'chat-B' } }
  const choose = async ids => (await route.fetch(new Request('http://localhost' + route.path, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ op: 'selection', args: { sessionId: 'chat-A', ids } }),
  }))).json()
  const { libraries } = await choose()
  const [a, b] = libraries.map(row => row.id)
  assert.match((await choose([a])).error, /有效会话/)
  for (const item of [agent, otherAgent]) {
    agents.set(item.session.id, item)
    events.get('agent/created')({ agent: item })
  }
  assert.equal(tools.getAll(agent).length, 0)
  await choose([a])
  assert.equal(tools.getAll(agent).length, 8)
  assert.equal(tools.getAll(otherAgent).length, 0)
  assert.equal(context.text({ agent: otherAgent }), '')
  const run = async (method, args) => JSON.parse(await tools.get(method, agent).execute(args, { agent, signal: AbortSignal.timeout(15000) }))
  const path = '归档/测试.md'
  await assert.rejects(run('kb_save', { path, content: '拒绝' }), /未获批准/)
  approval = 'allowed-once'
  const original = await run('kb_save', { path, content: '# 装置\n压力保护', tags: ['设备'] })
  assert.ok(original.indexed)
  assert.equal((await run('kb_search', { query: '压力保护' })).results[0].path, path)
  const updated = await run('kb_update', { path, mode: 'append', expectedHash: original.revision, content: '设备检查' })
  const restored = await run('kb_update', { path, mode: 'restore', expectedHash: updated.revision, version: original.revision })
  assert.equal(restored.revision, original.revision)
  assert.equal((await run('kb_read', { path })).revision, original.revision)
  const manage = async (op, args, session) => (await route.fetch(new Request('http://localhost' + route.path, {
    method:'POST', headers:{ 'Content-Type':'application/json' }, body:JSON.stringify({ op, args, root, session }),
  }))).json()
  const { instance } = await manage('librarySession')
  const plan = await manage('importPlan', { files:[{ path:'待上传.md', size:3 }] }, instance)
  const batch = plan.data.id
  await manage('importApprove', { batch }, instance)
  await assert.rejects(run('kb_reindex', {}), /同库任务/)
  await assert.rejects(run('kb_save', { path:'不应创建.md', content:'占用' }), /同库任务/)
  await manage('importCancel', { batch }, instance)
  await run('kb_import', { path })
  // 已批准且无需外发的重建由库负责。对话被释放后，管理页仍可观察终态。
  const task = run('kb_reindex', {})
  const aborted = assert.rejects(task, /对话知识库选择已更改/)
  let state
  for (let i = 0; i < 150; i++) {
    state = await manage('status')
    if (state.method === 'kb_reindex') break
    await new Promise(resolve => setImmediate(resolve))
  }
  assert.equal(state.method, 'kb_reindex')
  events.get('agent/disposed')({ agent })
  await aborted
  assert.equal((await manage('status')).state, '已完成')
  events.get('agent/created')({ agent })
  await choose([a])
  assert.equal((await run('kb_list', { tag: '设备' })).total, 1)
  assert.equal((await run('kb_inspect', {})).notes, 1)
  const chat = async (method, args) => JSON.parse(await tools.get(method).execute(args, { agent, signal: AbortSignal.timeout(15000) }))
  await choose([])
  assert.equal(tools.getAll(agent).length, 0)
  await assert.rejects(chat('kb_list', {}), /未选择/)
  await choose([a, b])
  assert.match(context.text({ agent }), /甲库.*乙库/)
  assert.doesNotMatch(context.text({ agent }), /vault-/)
  await assert.rejects(tools.get('kb_list').execute({}, { agent: { ...agent }, signal: AbortSignal.timeout(1000) }), /无效会话/)
  await assert.rejects(chat('kb_save', { path, content: '禁止广播' }), /指定/)
  await chat('kb_save', { path, content: '乙库的压力保护记录', library: b })
  const hits = await chat('kb_search', { query: '压力保护' })
  assert.deepEqual(hits.libraries.map(row => [row.library, row.results[0].path]), [[a, path], [b, path]])
  assert.match((await chat('kb_read', { path, library: b })).content, /乙库/)
  await Promise.all([1,2,3].map(async () => {
    assert.equal((await chat('kb_list', { library: b })).library, b)
  }))
  assert.doesNotMatch((await chat('kb_read', { path, library: a })).content, /乙库/)
  await choose([b])
  await assert.rejects(chat('kb_read', { path, library: a }), /未选中/)
  assert.equal((await chat('kb_list', {})).library, b)
  await choose([])
  await assert.rejects(chat('kb_read', { path }), /未选择/)
  await choose([b])
  events.get('agent/disposed')({ agent })
  assert.deepEqual((await choose()).ids, [])
  console.log('DSH 工具定义、两份技能、拒绝写入、混合检索、八工具、恢复版本通过')
} finally {
  await dispose?.()
  await rm(other, { recursive: true, force: true, maxRetries: 8, retryDelay: 150 })
  await rm(root, { recursive: true, force: true, maxRetries: 8, retryDelay: 150 })
}
