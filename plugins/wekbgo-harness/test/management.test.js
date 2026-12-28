import test from 'node:test'
import assert from 'node:assert/strict'
import { defaults, environment, routeNames, validateSettings } from '../lib/config.js'
import { registerManagement } from '../lib/management.js'
import { checkOverlap } from '../lib/config.js'
import { join } from 'node:path'

test('多库拒绝同目录、父子目录，允许名称前缀相同的相邻目录', async () => {
  const root = join(import.meta.dirname, '未创建')
  const child = join(root, '内部')
  assert.match(await checkOverlap(root, [root]), /已登记/)
  assert.match(await checkOverlap(root, [child]), /互相包含/)
  assert.match(await checkOverlap(child, [root]), /互相包含/)
  assert.equal(await checkOverlap(root + '2', [root]), undefined)
  if (process.platform === 'win32') assert.match(await checkOverlap(root, [root.toUpperCase()]), /已登记/)
})
import { visionImport } from '../lib/vision.js'

test('按接入方式显示实际接收方，配置只保存引用', async () => {
  const config = { ...defaults, parser: 'mineru', mineruMode: 'cloud', mineruCredential: 'TEST_KEY' }
  const env = await environment({ credentials: { resolve: async () => ({ value: 'synthetic' }) } }, config)
  assert.equal(env.WEKBGO_MINERU_URL, 'https://mineru.net/api/v4')
  assert.equal(env.WEKBGO_MINERU_KEY, 'synthetic')
  assert.match(routeNames(config, 'kb_import')[0], /完整原件/)
  assert.deepEqual(routeNames(config, 'kb_read'), [])
  assert.throws(() => routeNames(config, 'kb_inspect', { probe: 'full' }))
  await assert.rejects(environment({}, { ...defaults, configVersion: 2 }))
})

test('管理页换库隔离、外发确认、任务取消和禁止修改原文', async () => {
  const config = { ...defaults, embeddingProvider: 'openai', embeddingUrl: 'https://example.org' }
  let route, count = 0
  registerManagement({ connection: { fetch: { register: value => { route = value } } } }, config, async () => ({
    request(op, args, signal) {
      if (op === 'kb_record') return null
      if (op === 'kb_preflight') return { documents: 8, size: 500, disk: 1024 }
      count++
      if (op === 'kb_search') return { results: [] }
      return new Promise((_, reject) => signal.addEventListener('abort', reject))
    },
  }))
  const post = async body => (await route.fetch(new Request('https://example.org' + route.path, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body),
  }))).json()
  const { instance: session, root } = await post({ op: 'status' })
  assert.equal(root, config.root)
  assert.ok((await post({ op: 'kb_list', session: 'old' })).error)
  assert.ok((await post({ op: 'kb_save', session })).error)
  for (const op of ['kb_search', 'kb_reindex']) {
    const args = op === 'kb_search' ? { query: '测试' } : {}
    const { targets, token } = await post({ op, session, args })
    assert.ok(targets.length > 0)
    await post({ op, session, args, consent: token })
    assert.ok((await post({ op, session, args, consent: token })).error)
  }
  await new Promise(resolve => setImmediate(resolve))
  const running = await post({ op: 'status' })
  assert.equal(running.state, '进行中')
  assert.equal((await post({ op: 'kb_reindex', session })).id, running.id)
  assert.equal(count, 2)
  await post({ op: 'cancel', session, args: { id: running.id } })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal((await post({ op: 'status' })).state, '已取消')
})

test('宿主视觉切块共享次数和输出预算', async () => {
  let used, wrong = false, calls = 0, sections = 2
  const signal = new AbortController().signal
  const host = {
    llm: { resolveModelInfo: () => ({ inputModalities: ['image'] }), async *stream({ messages }) {
      calls++
      const region = wrong ? 'wrong' : messages[0].content[0].text.match(/值为 (.)。/)[1]
      yield { type: 'text-delta', text: JSON.stringify({ binding: messages[0].content[0].text.split("binding=")[1], page: 1, region, text: '正文', review: false }) }
      if (used !== undefined) yield { type: 'usage', usage: { outputTokens: used } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    } }, attachments: { saveImage: () => ({}) },
  }
  const run = () => ({ page: 1, pages: 1, revision: 'v1', complex: true, tiles: ['a','b','c','d'].slice(0, sections).map(region => ({ region, image: 'iVBORw0KGgo=' })) })
  const parse = opts => visionImport(host, { ...defaults, visionProvider: 'local', visionModel: 'image', ...opts }, { signal, agent: {} }, run, '输入.pdf')
  assert.equal((await parse({})).pages[0].tiles.length, 2)
  await assert.rejects(parse({ parseBudget: 1 }))
  await assert.rejects(parse({ outputBudget: 4096 }))
  used = 256
  assert.equal((await parse({ outputBudget: 512 })).pages[0].tiles.length, 2)
  used = 513
  await assert.rejects(parse({ outputBudget: 512 }))
  used = undefined
  sections = 4
  calls = 0
  await assert.rejects(parse({ parseBudget: 2 }), /预算/)
  assert.equal(calls, 2)
  wrong = true
  await assert.rejects(parse({}), /转录结果/)
})

test('设置保存前拦截缺失的布局文件、纯文字路由和错误区域尺寸', async () => {
  const host = { llm: { resolveModelInfo: async (_, model) => ({ inputModalities: [model] }) } }
  const input = { parser: 'vlm', visionProvider: 'local', visionModel: 'text' }
  await assert.rejects(validateSettings(host, defaults, input), /支持图片/)
  await validateSettings(host, defaults, { ...input, visionModel: 'image' })
  await assert.rejects(validateSettings(host, defaults, { visionEdge: 123 }), /边长/)
  await assert.rejects(validateSettings(host, defaults, { parser: 'mineru', mineruLayout: 'local',
    mineruUrl: 'https://example.invalid', layoutModel: import.meta.dirname + '/missing.onnx' }), /找不到本地布局模型/)
  assert.equal(defaults.parser, 'auto')
})

test('分片上传失败后释放占用，重新导入无需等待过期', async () => {
  let route, i = 0
  const cancelled = []
  const worker = { request(method, params, signal) {
    if (method === 'kb_record') return null
    if (params.mode === 'start') return { id: String(++i) }
    if (params.mode === 'append') throw new Error('写入失败')
    if (params.mode === 'cancel') cancelled.push([params.key, signal])
    return true
  } }
  registerManagement({ connection: { fetch: { register: value => { route = value } } } }, defaults, async () => worker)
  const post = async body => (await route.fetch(new Request('https://example.org' + route.path, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body),
  }))).json()
  const { instance: session } = await post({ op: 'status' })
  const upload = args => post({ op: 'upload', session, args })
  const start = { mode: 'start', name: '记录.txt', size: 1 }
  assert.equal((await upload(start)).data.id, '1')
  assert.ok((await upload({ mode: 'append', id: '1', data: 'YQ==', offset: 0 })).error)
  assert.deepEqual(cancelled, [['1', undefined]])
  assert.equal((await upload(start)).data.id, '2')
  assert.ok((await upload({ mode: 'cancel', id: '1' })).error)
  assert.ok((await upload({ mode: 'cancel', id: '2' })).data)
})
