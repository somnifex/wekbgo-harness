// ELECTRON_RUN_AS_NODE=1 时从安装目录读取 DSH 自带的工具定义，无需写入用户 profile。
import { registerHooks } from 'node:module'
import { dirname, join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { mkdtemp, readdir, rm } from 'node:fs/promises'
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
const tools = new Map()
const root = await mkdtemp(join(import.meta.dirname, 'vault-'))
let dispose, skills, approval = 'rejected'
const host = {
  on() {},
  tools: { register: tool => tools.set(tool.name, tool) },
  skills: { registerProvider: fn => { skills = fn() } },
  effect: fn => { dispose = fn() },
  inject: (inject, fn) => fn(host),
  get: key => key === 'approval' ? { request: async () => approval } : undefined,
}
try {
  // 关闭时未完成的分片需要由原生进程清理，下一次打开应能直接复用同一目录。
  const env = await environment({}, { ...defaults, root })
  for (let n = 0; n < 3; n++) {
    const worker = await startWorker(env)
    try {
      const { id } = await worker.request('kb_upload', { mode: 'start', path: '上传.txt', size: 10 })
      await worker.request('kb_upload', { mode: 'append', key: id, offset: 0, data: 'YQ==' })
    } finally { await worker.dispose() }
    assert.equal(worker.child.exitCode, 0)
    assert.ok(!(await readdir(join(root, '.wekbgo'))).some(file => file.startsWith('upload-')))
  }
  apply(host, Config({ root }))
  assert.equal(tools.size, 8)
  const { candidates } = await skills.list()
  assert.equal(candidates.length, 2)
  for (const item of candidates) assert.ok((await skills.get(item)).content.length > 100)
  const run = async (name, args) => JSON.parse(await tools.get(name).execute(args, { signal: new AbortController().signal }))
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
  await run('kb_import', { path })
  await run('kb_reindex', {})
  assert.equal((await run('kb_list', { tag: '设备' })).total, 1)
  assert.equal((await run('kb_inspect', {})).notes, 1)
  console.log('DSH 工具定义、两份技能、拒绝写入、混合检索、八工具、恢复版本通过')
} finally {
  await dispose?.()
  await rm(root, { recursive: true, force: true, maxRetries: 8, retryDelay: 150 })
}
