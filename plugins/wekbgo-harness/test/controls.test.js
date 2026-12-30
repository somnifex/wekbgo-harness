import test from 'node:test'
import assert from 'node:assert/strict'
import { defaults, environment, validateSettings, routeNames } from '../lib/config.js'
import { managementRoute } from '../lib/management.js'
import { check, permit } from '../lib/tools.js'
import { visionImport } from '../lib/vision.js'

function client(host, config = defaults, request = () => null) {
  const route = managementRoute(config, async () => ({ request }), undefined, host)
  return async (op, args = {}, session, consent) => (await route.fetch(new Request('http://localhost' + route.path, {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ op, args, session, consent }),
  }))).json()
}

test('MinerU 支持内网 HTTP、自签 HTTPS，并遵守宿主的精确域名授权', async t => {
  const previous = { ...process.env }
  t.after(() => {
    for (const k of ['SSRF_WHITELIST','SSRF_WHITELIST_EXTRA','SSRF_DNS_WHITELIST_ONLY']) {
      if (previous[k] === undefined) delete process.env[k]
      else process.env[k] = previous[k]
    }
  })
  const config = { ...defaults, parser:'mineru', mineruUrl:'https://docs.example.org/v1' }
  delete process.env.SSRF_DNS_WHITELIST_ONLY
  for (const mineruMode of ['compatible', 'self']) {
    const env = await environment({}, { ...config, mineruMode, mineruUrl: 'http://[::1]:8000' })
    assert.equal(env.SSRF_WHITELIST, '::1')
    assert.equal(env.WEKBGO_MINERU_INSECURE_TLS, undefined)
    assert.equal((await environment({}, { ...config, mineruMode })).WEKBGO_MINERU_INSECURE_TLS, 'true')
    assert.equal((await environment({}, { ...config, mineruMode, mineruSkipTlsVerify: false })).WEKBGO_MINERU_INSECURE_TLS, 'false')
  }
  assert.equal((await environment({}, { ...config, mineruMode: 'cloud' })).WEKBGO_MINERU_INSECURE_TLS, undefined)
  process.env.SSRF_DNS_WHITELIST_ONLY = 'true'
  process.env.SSRF_WHITELIST = '*.example.org,other.example.org'
  process.env.SSRF_WHITELIST_EXTRA = 'docs.example.org.evil.invalid'
  assert.equal((await environment({},config)).SSRF_WHITELIST,undefined)
  process.env.SSRF_WHITELIST_EXTRA = 'DOCS.example.org,other.example.org'
  const env = await environment({},config)
  assert.equal(env.SSRF_WHITELIST,'docs.example.org')
  assert.equal(env.SSRF_DNS_WHITELIST_ONLY,'true')
  assert.equal((await environment({},defaults)).SSRF_WHITELIST,undefined)
  assert.equal((await environment({}, { ...config, mineruUrl:'http://docs.example.org/v1' })).SSRF_WHITELIST, 'docs.example.org')
})

test('MinerU 样张只允许设置页确认，拒绝会话工具、过期和重复请求', async () => {
  const calls = []
  const config = { ...defaults, parser: 'mineru', mineruUrl: 'https://example.invalid/v1' }
  const post = client({}, config, (op, args) => {
    if (op === 'kb_record') return null
    calls.push([op, args.probe])
    return { capabilities: { layout: false, text: true }, calls: 2 }
  })
  const op = 'kb_inspect', args = { probe: 'basic' }
  for (const probe of ['basic','full','table','formula','image']) assert.throws(() => check(op, { probe }))
  check(op, { probe: 'embedding' })
  const { instance } = await post('status')
  const { token, targets } = await post(op, args, instance)
  assert.match(targets.at(-1), /最多 2 次/)
  assert.ok((await post(op, args, 'expired', token)).error)
  assert.equal(calls.length, 0)
  const result = await post(op, args, instance, token)
  assert.deepEqual(result.data.capabilities, { layout: false, text: true })
  assert.ok((await post(op, args, instance, token)).error)
  assert.deepEqual(calls, [[op,'basic']])
})

test('凭据按档案和用途隔离，设置预检不解析密钥，不可写和失效均拒绝', async () => {
  let writable = true, resolves = 0
  const store = new Map()
  const credentials = {
    describe: name => ({ writable, configured: store.has(name), masked: 'hidden' }),
    resolve(name) { resolves++; return { value: store.get(name) } },
    set: (name, value) => store.set(name, value),
  }
  const host = { profile: { dir: 'a' }, credentials }
  const call = client(host)
  const channel = 'embedding'
  const { name } = await call('credential', { channel })
  assert.notEqual(name, (await call('credential', { channel: 'rerank' })).name)
  assert.notEqual(name, (await client({ profile: { dir: 'b' }, credentials })('credential', { channel })).name)
  assert.ok((await call('credential', { channel, name: 'OTHER', value: 'example', replace: false })).error)
  const config = { ...defaults, embeddingCredential: name, embeddingProvider: 'openai', embeddingUrl: 'https://example.invalid/v1' }
  await assert.rejects(validateSettings(host, defaults, config), /凭据/)
  const saved = await call('credential', { channel, name, value: 'example', replace: false })
  assert.deepEqual(saved, { name, configured: true, writable: true, saved: true })
  writable = false
  assert.ok((await call('credential', { channel, name, value: 'denied', replace: true })).error)
  await validateSettings(host, defaults, config)
  assert.equal(resolves, 0)
  assert.equal((await environment(host, config)).WEKBGO_EMBEDDING_KEY, 'example')
  store.clear()
  await assert.rejects(environment(host, config), /凭据/)
})

test('管理页和工具分别确认向量化与重排，拒绝第二项不会执行或复用旧确认', async () => {
  const config = { ...defaults, embeddingProvider: 'openai', embeddingUrl: 'https://embed.invalid/v1', embeddingModel: 'A',
    rerank: true, rerankModel: 'B', rerankUrl: 'https://rerank.invalid/v1/rerank' }
  const op = 'kb_search', args = { query: '设备' }
  let executed = 0
  const call = client({}, config, method => { if (method === op) executed++ })
  const { instance } = await call('status')
  const start = () => call(op, args, instance)
  const first = await start()
  assert.match(first.targets.join(), /embed.invalid/)
  assert.doesNotMatch(first.targets.join(), /rerank.invalid/)
  const second = await call(op, args, instance, first.token)
  assert.match(second.targets.join(), /rerank.invalid/)
  assert.notEqual(first.token, second.token)
  assert.ok((await call(op, { query: '其他' }, instance, second.token)).error)
  assert.equal(executed, 0)
  const next = await call(op, args, instance, (await start()).token)
  await call(op, args, instance, next.token)
  assert.equal(executed, 1)
  const reasons = []
  const approval = { request({ reason }) { reasons.push(reason); return reasons.length === 1 ? 'allowed-once' : 'denied' } }
  await assert.rejects(permit({ approval }, { signal: AbortSignal.timeout(1000) }, op, args, ['库'], routeNames(config, op)), /批准/)
  assert.equal(reasons.length, 2)
  assert.deepEqual(routeNames(config, op, { mode: 'keyword' }), [])
})

test('按会话和渠道核对审批，只有禁止审批时检索才改查本地索引', async () => {
  const session = {}
  const exec = { agent:{session}, signal:AbortSignal.timeout(1000) }
  let policy, calls = 0
  const approval = {
    config:{policy:'never'},
    overrideOf(current) { assert.equal(current,session); return policy },
    request() { calls++; policy = 'never'; return 'allowed-once' },
  }
  const search = () => permit({approval}, exec, 'kb_search', {}, ['库'], ['向量','重排'])
  assert.equal(await search(),'keyword')
  assert.equal(await permit({approval}, exec, 'kb_search', {}, []),undefined)
  for (const method of ['kb_save','kb_import','kb_update','kb_reindex','kb_inspect']) {
    await assert.rejects(permit({approval}, exec, method, {}, ['库']), /never/)
  }
  assert.equal(calls,0)
  policy = 'ask'
  assert.equal(await search(),'keyword')
  assert.equal(calls,1)
  policy = 'ask'
  for (const [outcome, reason] of [['rejected',/拒绝/],['cancelled',/取消/],['unavailable',/不可用/]]) {
    approval.request = () => outcome
    await assert.rejects(search(),reason)
  }
  approval.request = () => { throw new Error('internal') }
  await assert.rejects(search(),/请求失败/)
  approval.request = () => 'allowed-once'
  assert.equal(await search(),undefined)
  exec.signal = AbortSignal.abort()
  await assert.rejects(search(),{name:'AbortError'})
})

test('目录排除文字模型，测试图片只发往所选模型，附件失效或跨任务响应拒绝入库', async () => {
  let calls = 0, replay, expired = false
  const host = {
    attachments: { imageLimits: { maxImageDimension: 1024, maxImagePixels: 640000 }, saveImage: () => ({}),
      async readImage() { if (expired) throw Error(); return { data: Buffer.alloc(1) } } },
    llm: { listProviders: () => [{ id: 'local' }], listModels: () => ['text', 'image'].map(id => ({ id, inputModalities: [id] })),
      resolveModelInfo: (_, model) => ({ inputModalities: [model] }),
      async *stream({ messages, model }) {
        assert.equal(model, 'image')
        calls++
        const binding = messages[0].content[0].text.split('binding=')[1]
        if (binding) replay ??= JSON.stringify({ page: 1, text: '样本', review: false, binding })
        yield { type: 'text-delta', text: binding ? replay : 'blue' }
        yield { type: 'finish', reason: { kind: 'stop' } }
      },
    },
  }
  const call = client(host)
  assert.equal((await call('visionModels')).models.length, 1)
  assert.equal((await call('probeVision', { provider: 'local', model: 'text' })).ok, false)
  assert.equal((await call('probeVision', { provider: 'local', model: 'image' })).ok, true)
  const config = { ...defaults, parser: 'vlm', visionProvider: 'local', visionModel: 'image' }
  assert.equal((await environment(host, config)).WEKBGO_VLM_MAX_EDGE, '800')
  const parse = () => visionImport(host, config, { agent: {}, signal: AbortSignal.timeout(1000) },
    () => ({ revision: 'r1', page: 1, pages: 1, complex: true, image: 'iVBORw0KGgo=' }), '样本.pdf')
  await parse()
  await assert.rejects(parse(), /任务不匹配/)
  expired = true
  await assert.rejects(parse(), /已失效/)
  assert.equal(calls, 3)
})

test('独立布局与本地文件隔离，检测授权绑定当前配置和档案', async () => {
  let reads = 0
  const host = { profile: { dir: 'a' }, credentials: {
    describe: () => ({ configured: true, writable: true }),
    resolve() { reads++; return { value: 'synthetic' } },
  } }
  const call = client(host)
  const config = { ...defaults, parser: 'mineru', mineruUrl: 'https://example.invalid/v1', mineruLayout: 'service',
    layoutUrl: 'http://127.0.0.1:9876/layout/', layoutModel: 'old.onnx', layoutCredential: (await call('credential', { channel: 'layout' })).name }
  const env = await environment(host, config, true)
  assert.equal(env.WEKBGO_LAYOUT_URL, config.layoutUrl)
  assert.equal(env.WEKBGO_LAYOUT_MODEL, undefined)
  assert.equal(routeNames(config, 'kb_import')[1], '版面分析 · ' + config.layoutUrl)
  const first = await call('validateSettings', config)
  assert.equal(first.layout, config.layoutUrl)
  assert.ok(first.consent && !first.ok)
  assert.ok((await client(host)('probeLayout', {}, undefined, first.consent)).error)
  assert.ok((await call('validateSettings', { ...config, layoutUrl: '' })).error)
  assert.ok((await call('probeLayout', {}, undefined, first.consent)).error)
  assert.ok((await call('validateSettings', { ...config, layoutCredential: 'OTHER' })).error)
  assert.ok((await call('validateSettings', { ...config, layoutUrl: 'http://example.invalid' })).error)
  assert.equal(reads, 0)
})
