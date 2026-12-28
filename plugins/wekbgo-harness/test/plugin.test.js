import test from 'node:test'
import assert from 'node:assert/strict'
import { EventEmitter, getEventListeners } from 'node:events'
import { PassThrough } from 'node:stream'
import { environment, defaults } from '../lib/config.js'
import { check, permit, previewChange } from '../lib/tools.js'
import { Worker, nativeEnvironment, startupFailure } from '../lib/worker.js'
import { visionImport } from '../lib/vision.js'

test('Windows 启动异常保留有符号和无符号退出码，不输出底层路径', () => {
  for (const code of [-1073741515, 0xC0000135]) assert.match(startupFailure('目录检查', code).message, /0xC0000135.*动态链接库/)
  assert.match(startupFailure('知识库程序启动', 'EPERM').message, /EPERM.*拒绝执行/)
  assert.match(startupFailure('知识库初始化', 'private-path').message, /UNKNOWN/)
  assert.match(startupFailure('知识库初始化', 12).message, /索引/)
  for (const [stderr, label] of [
    ['Exception 0xc000001d 0x0', '0xc000001d'], ['panic: private-path', 'panic'],
    ['fatal error: out of memory', '内存'], ['runtime: failed to create new OS thread (errno=8)', '系统错误 8'],
    ['fatal error: unknown', 'fatal error'], ['', '未识别'],
  ]) {
    const msg = startupFailure('知识库初始化', 2, stderr + '\nprivate-path').message
    assert.ok(msg.includes(label))
    assert.doesNotMatch(msg, /private-path/)
  }
})

test('Windows 兼容层仅注入到显式启用的原生进程环境', () => {
  const platform = Object.getOwnPropertyDescriptor(process, 'platform')
  const env = Object.freeze({ PATH: 'unchanged' })
  try {
    Object.defineProperty(process, 'platform', { value: 'win32' })
    assert.equal(nativeEnvironment(env), env)
    assert.equal(nativeEnvironment(env, false), env)
    assert.deepEqual(nativeEnvironment(env, true), { PATH: 'unchanged', __COMPAT_LAYER: 'WIN8RTM' })
    assert.equal(env.__COMPAT_LAYER, undefined)
    Object.defineProperty(process, 'platform', { value: 'linux' })
    assert.equal(nativeEnvironment(env, true), env)
  } finally { Object.defineProperty(process, 'platform', platform) }
})

test('修改预览按当前版本读取，追加和恢复分别显示差异', async () => {
  const args = { path: '记录.md', mode: 'restore', version: 'old', expectedHash: 'latest' }
  const run = async (method, query) => {
    assert.equal(method, 'kb_read')
    assert.equal(query.revision, query.version || 'latest')
    return { content: '标题\n' + (query.version ? '原记录' : '更新后的记录') }
  }
  const preview = await previewChange(run, args)
  assert.match(preview, /第 2 行/)
  assert.match(preview, /− 更新后的记录/)
  assert.match(preview, /\+ 原记录/)
  assert.match(await previewChange(run, { ...args, mode: 'append', content: '处理完成' }), /追加内容/)
})

test('对比跨分页修改，保留完整多行差异', async () => {
  const prefix = '原记录\n'.repeat(3000)
  const content = prefix + '新内容\n' + '甲'.repeat(800) + '\n结束'
  const result = await previewChange(async (_, { cursor }) => cursor ? { content: '原内容\n结束' } : { content: prefix, cursor: '12000' },
    { mode: 'replace', path: '样本.md', expectedHash: 'old', content })
  assert.match(result, /第 3001 行起/)
  assert.ok(result.includes('甲'.repeat(800)))
  assert.doesNotMatch(result, /原记录|结束/)
})

test('路径与未授权字段', () => {
  for (const path of ['../a.md', '.env', 'A:/x', '目录/../笔记', '/外部']) assert.throws(() => check('kb_read', { path }))
  assert.throws(() => check('kb_import', { path: '笔记.md', endpoint: 'https://example.test' }))
  assert.throws(() => check('kb_search', { query: '中文', limit: 101 }))
  check('kb_update', { mode: 'move', moves: [{ from: '旧.md', to: '新.md', revision: 'a' }] })
})

test('本地配置忽略未选择的远程字段', async () => {
  assert.equal(defaults.root, '~/WeKnowledge')
  const env = await environment({}, { ...defaults, mineruUrl: 'x', embeddingCredential: 'invalid' })
  assert.equal(defaults.windowsCompatibility, false)
  assert.equal(env.WEKBGO_WINDOWS_COMPATIBILITY, undefined)
  assert.equal((await environment({}, { ...defaults, windowsCompatibility: true })).WEKBGO_WINDOWS_COMPATIBILITY, '1')
  assert.equal(env.WEKBGO_EMBEDDING_PROVIDER, 'local')
  assert.ok(!env.WEKBGO_MINERU_URL && !env.WEKBGO_EMBEDDING_KEY)
})

test('授权服务缺失时禁止写操作', async () => {
  await assert.rejects(permit({}, { signal: new AbortController().signal }, 'kb_save', { content: 'a' }, []))
})

test('乱序、拆包、中文、取消与迟到响应', async () => {
  const child = Object.assign(new EventEmitter(), { stdout: new PassThrough(), stdin: new PassThrough() })
  const frames = []
  child.stdin.on('data', b => frames.push(JSON.parse(b)))
  const worker = new Worker(child)
  const controller = new AbortController()
  const first = worker.request('kb_import', {}, controller.signal)
  const second = worker.request('kb_list', {})
  controller.abort()
  await assert.rejects(first, { name: 'AbortError' })
  assert.equal(frames[2].params.id, frames[0].id)
  const raw = Buffer.from([1, 0, 2].map(i => JSON.stringify({ id: frames[i].id, v: 1, result: '中文' + i }) + '\n').join(''))
  for (const byte of raw) child.stdout.write(Buffer.of(byte))
  assert.equal(await second, '中文1')
  const rebuild = worker.request('kb_reindex', {})
  child.stdout.write(JSON.stringify({ id: frames.at(-1).id, v: 1, error: { code: 'INDEX_FULL' } }) + '\n')
  await assert.rejects(rebuild, /索引空间不足/)
  for (const [code, expected] of [['MINERU_LOCAL', /本地 MinerU 离线模型/], ['CORE_ERROR', /知识库操作失败/],
    ['OFFICE_MISSING', /需要安装 LibreOffice/], ['OFFICE_OUTPUT', /转换结果无效/], ['READER_TIMEOUT', /转换或识别超时/]]) {
    const request = worker.request('kb_import', {})
    child.stdout.write(JSON.stringify({ id: frames.at(-1).id, v: 1, error: { code, message: '本地 MinerU 离线模型未通过校验' } }) + '\n')
    await assert.rejects(request, expected)
  }
  const paused = worker.request('kb_import', {})
  child.stdout.write(JSON.stringify({ id: frames.at(-1).id, v: 1, error: { code: 'PARSE_BUDGET', reviewPage: 7, message: 'private-path' } }) + '\n')
  await assert.rejects(paused, { code: 'PARSE_BUDGET', reviewPage: 7, message: '解析预算已用尽' })
  assert.equal(worker.pending.size, 0)
  worker.dispose()
})

test('仅增强复杂页，跨页响应及截断被拒绝', async () => {
  const exec = { signal: new AbortController().signal, agent: { model: { current: () => ({ model: '图片', provider: 'local' }) } } }
  let calls = 0, page = 2, kind = 'stop'
  const host = {
    llm: { resolveModelInfo: () => ({ inputModalities: ['image'] }), async *stream({ messages }) {
      calls++
      yield { type: 'text-delta', text: JSON.stringify({ binding: messages[0].content[0].text.split("binding=")[1], page, text: '正文', review: false }) }
      yield { type: 'finish', reason: { kind } }
    } },
    attachments: { saveImage: () => ({}) },
  }
  const run = (_, args) => ({ image: 'iVBORw0KGgo=', pages: 2, revision: 'rev', page: args.page, complex: args.page === 2 })
  const parse = () => visionImport(host, defaults, exec, run, '测试.pdf')
  assert.equal((await parse()).pages[0].page, 2)
  assert.equal(calls, 1)
  page = 1
  await assert.rejects(parse())
  page = 2
  kind = 'length'
  await assert.rejects(parse())
})

test('管道断连时清空残帧、所有请求和取消监听，重复关闭等待同一进程', async () => {
  const child = Object.assign(new EventEmitter(), { stdout: new PassThrough(), stdin: new PassThrough(), pid: 42, exitCode: null })
  const worker = new Worker(child)
  const { signal } = new AbortController()
  const requests = Array.from({ length: 8 }, () => worker.request('kb_read', {}, signal))
  const failed = Promise.all(requests.map(p => assert.rejects(p, /连接中断/)))
  child.stdout.write('片段'.repeat(50000))
  assert.ok(worker.frameBytes > 0)
  child.stdout.destroy(new Error('管道断开'))
  await failed
  assert.equal(worker.pending.size, 0)
  assert.equal(worker.frameBytes, 0)
  assert.equal(worker.fragments.length, 0)
  assert.equal(getEventListeners(signal, 'abort').length, 0)
  assert.ok(child.stdin.writableEnded)
  const done = worker.dispose()
  assert.ok(done instanceof Promise)
  assert.equal(done, worker.dispose())
  child.emit('close', 0)
  await done
})

test('写管道同步失败和超时均可回收请求', async () => {
  for (const broken of [true, false]) {
    const child = Object.assign(new EventEmitter(), { stdout: new PassThrough(), stdin: new PassThrough() })
    if (broken) child.stdin.write = () => { throw new Error('已断开') }
    const worker = new Worker(child)
    const { signal } = new AbortController()
    await assert.rejects(worker.request('kb_read', {}, signal, 10), broken ? /连接中断/ : /超时/)
    assert.equal(worker.pending.size, 0)
    assert.equal(getEventListeners(signal, 'abort').length, 0)
    await worker.dispose()
  }
})
