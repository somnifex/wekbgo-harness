import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { cpSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { createServer as httpServer } from 'node:http'
import { createServer, connect } from 'node:net'
import { DatabaseSync } from 'node:sqlite'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'

assert.equal(process.platform, 'linux', 'Run on Linux or WSL for POSIX shutdown signals')
const host = '127.0.0.1'
const root = fileURLToPath(new URL('../../', import.meta.url))
const docker = (...args) => execFileSync('docker', args, { encoding: 'utf8' }).trim()
async function freePort() {
  const server = createServer().listen(0, host)
  await once(server, 'listening')
  const port = server.address().port
  server.close()
  await once(server, 'close')
  return String(port)
}
async function until(check, reason, attempts = 150) {
  for (let i = 0; i < attempts; i++) {
    if (await check()) return
    await delay(100)
  }
  throw new Error(reason)
}

const key = randomBytes(32)
key[0] = 0xfb // Exercise the different standard and URL-safe alphabets.
const base64 = key.toString('base64')
const url = key.toString('base64url')
const keys = [key.toString('hex'), base64, base64.slice(0, -1), url, url + '=']
process.env.E2E_PASSWORD = randomBytes(24).toString('hex')
process.env.E2E_LOCAL_PORT = await freePort()
process.env.E2E_MOCK_PORT = await freePort()
process.env.E2E_REGISTER = '1'
const { channel, login, origin, user } = await import('./client.mjs')
const temp = mkdtempSync(join(tmpdir(), 'wekbgo-lifecycle-'))
const exe = join(temp, 'server')
const env = {
  PATH: process.env.PATH, HOME: temp, SERVER_HOST: host, SERVER_PORT: process.env.E2E_LOCAL_PORT,
  DB_DRIVER: 'sqlite', DB_PATH: join(temp, 'lifecycle.db'), RETRIEVE_DRIVER: 'sqlite',
  JWT_SECRET: randomBytes(32).toString('hex'), GIN_MODE: 'release', LOG_LEVEL: 'info',
  STORAGE_TYPE: 'local', LOCAL_STORAGE_BASE_DIR: join(temp, 'objects'), SSRF_WHITELIST_EXTRA: host,
  WEKBGO_BOOTSTRAP_SYSTEM_ADMIN_EMAIL: 'admin@example.test', AUTO_INIT_DB: 'true',
  NEO4J_ENABLE: 'false', REDIS_DB: '0', DOCREADER_ADDR: '',
}
let modelID, redis, mock

async function checkLimit(redisAddr) {
  // Independent SQLite files keep the shared Redis limiter as the only common state.
  const children = []
  try {
    const clients = []
    for (const namespace of ['same', 'same', 'separate']) {
      const port = await freePort()
      const base = 'http://' + host + ':' + port
      const app = spawn(exe, [], { cwd: temp, stdio: 'ignore', env: {
        ...env, REDIS_ADDR: redisAddr, STREAM_MANAGER_TYPE: 'redis', WEKBGO_REDIS_NAMESPACE: namespace,
        SERVER_PORT: port, DB_PATH: join(temp, port + '.db'), SYSTEM_AES_KEY: keys[0],
      } })
      children.push({ app, exited: once(app, 'close') })
      await until(() => fetch(base + '/health').then(r => r.ok, () => false), 'Replica unavailable')
      const post = (path, body, token) => fetch(base + '/api/v1/auth/' + path, {
        method: 'POST', body: JSON.stringify(body), signal: AbortSignal.timeout(5000),
        headers: { 'Content-Type': 'application/json', ...(token && { Authorization: 'Bearer ' + token }) },
      })
      const registration = await post('register', { username: 'LimitTest', ...user })
      assert(registration.ok)
      const { token } = await (await post('login', user)).json()
      assert(token)
      // An invalid field exercises the route without invoking any account operation.
      clients.push(async () => (await post('me/close/verify', { unknown: true }, token)).status)
    }
    for (let i = 0; i < 30; i++) assert.equal(await clients[i % 2](), 400)
    assert.equal(await clients[0](), 429)
    assert.equal(await clients[1](), 429)
    assert.equal(await clients[2](), 400)
    console.log('Shared Redis limit and namespace isolation passed')
  } finally {
    for (const { app } of children) app.kill('SIGTERM')
    await Promise.all(children.map(c => c.exited))
  }
}

async function slowUpload(api) {
  const source = await channel(api, 'upload')
  const { data: embedding } = await api('POST', '/models', {
    name: 'native', type: 'Embedding', channel_id: source.id,
    parameters: { embedding_parameters: { dimension: 768 } },
  }, 201)
  const { data: kb } = await api('POST', '/knowledge-bases', {
    name: 'upload', embedding_model_id: embedding.id,
  }, 201)
  const form = new FormData()
  form.append('file', new File([' '.repeat(1024 * 1024) + 'slow upload'], 'slow.txt', { type: 'text/plain' }))
  const path = '/api/v1/knowledge-bases/' + kb.id + '/knowledge/file'
  const loginResponse = await fetch(origin + '/api/v1/auth/login', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(user),
  })
  const { token } = await loginResponse.json()
  const data = new Request(origin + path, { method: 'POST', body: form })
  const bytes = new Uint8Array(await data.arrayBuffer())
  async function * body() {
    yield bytes.subarray(0, 1024)
    await delay(11000)
    yield bytes.subarray(1024)
  }
  const result = await fetch(data.url, { method: 'POST', body: body(), duplex: 'half',
    headers: { 'Content-Type': data.headers.get('content-type'), Authorization: 'Bearer ' + token } })
  assert.equal(result.status, 200)
  const { data: doc } = await result.json()
  await until(async () => (await api('GET', '/knowledge/' + doc.id)).data.parse_status === 'completed', 'Slow file not parsed')
  console.log('Slow upload passed')
}

async function checkRedisDisconnect(api, kbID) {
  const file = new FormData()
  file.append('file', new File(['断线期间上传的潮汐记录。'], 'offline.txt', { type: 'text/plain' }))
  file.append('process_config', JSON.stringify({ summary_enabled: false }))
  let path
  docker('pause', redis)
  try {
    const { data } = await api('POST', '/knowledge-bases/' + kbID + '/knowledge/file', file)
    path = '/knowledge/' + data.id
    const doc = (await api('GET', path)).data
    assert.equal(doc.parse_status, 'failed')
    assert.match(doc.error_message, /enqueue/i)
    const db = new DatabaseSync(env.DB_PATH, { readOnly: true })
    try {
      assert.equal(db.prepare('SELECT count(*) n FROM chunks WHERE knowledge_id=?').get(data.id).n, 0)
    } finally { db.close() }
  } finally { docker('unpause', redis) }
  await api('POST', path + '/reparse', {})
  await until(async () => (await api('GET', path)).data.parse_status === 'completed', 'Redis reparse timed out', 300)
  console.log('Redis disconnect and manual reparse passed')
}

async function checkDocumentConflicts(api) {
  const source = await channel(api, 'conflict', 'conflict/v1')
  const model = async (name, type = 'KnowledgeQA', parameters) => (await api('POST', '/models', {
    name, type, channel_id: source.id, parameters,
  }, 201)).data.id
  const { data: kb } = await api('POST', '/knowledge-bases', {
    name: 'conflicts', embedding_model_id: await model('fixed', 'Embedding', { embedding_parameters: { dimension: 768 } }),
    summary_model_id: await model('late-summary'),
    question_generation_config: { enabled: true, model_id: await model('late-questions'), question_count: 2 },
  }, 201)
  const config = { summary_enabled: false, question_generation_config: { enabled: false } }
  const file = new FormData()
  file.append('file', new File(['旧站点每天记录水位并在周末整理观测报告。'.repeat(10)], 'station.txt', { type: 'text/plain' }))
  file.append('process_config', JSON.stringify(config))
  const { data: doc } = await api('POST', '/knowledge-bases/' + kb.id + '/knowledge/file', file)
  const path = '/knowledge/' + doc.id
  const detail = async () => (await api('GET', path)).data
  await until(async () => (await detail()).parse_status === 'completed', 'Document parsing timed out')

  async function race(name, url, change, expected) {
    const ready = once(mock, 'message', { signal: AbortSignal.timeout(15000) })
    const pending = api('POST', url, {}, 400)
    try {
      const message = await Promise.race([ready, pending])
      assert.equal(message[0], name, 'Model did not pause for ' + name)
      await change()
    } finally {
      mock.send(name)
      await pending
    }
    assert.match((await pending).error.message, expected)
  }

  const db = new DatabaseSync(env.DB_PATH)
  try {
    const metadata = () => db.prepare('SELECT metadata FROM knowledges WHERE id=?').get(doc.id).metadata
    const write = db.prepare('UPDATE knowledges SET metadata=? WHERE id=?')
    const original = metadata()
    const preserved = { source_id: 'preserved', empty: [] }
    const broken = JSON.stringify({ ...preserved, process_overrides: { summary_enabled: 'bad' } })
    try {
      write.run(typeof original === 'string' ? broken : Buffer.from(broken), doc.id)
      const before = metadata()
      assert.deepEqual((await detail()).metadata, preserved)
      assert.deepEqual(metadata(), before)
    } finally { write.run(original, doc.id) }
    console.log('Malformed document metadata projection passed')

    const chunks = '/chunks/' + doc.id
    const text = (await api('GET', chunks)).data.find(c => c.chunk_type === 'text')
    const endpoint = '/chunks/by-id/' + text.id
    const read = async () => (await api('GET', endpoint)).data
    const revision = (await read()).content_revision
    const content = '新站点每小时测量潮位，数据每日汇总。'.repeat(10)
    const indexes = () => db.prepare('SELECT id,content FROM lite_embeddings WHERE knowledge_id=? ORDER BY id').all(doc.id)
    let edited
    await race('late-questions', endpoint + '/questions/regenerate', async () => {
      await api('PUT', chunks + '/' + text.id, { content, expected_revision: revision })
      edited = indexes()
      assert(edited.some(row => row.content.includes('新站点')))
    }, /chunk revision conflict/)
    const current = await read()
    assert.equal(current.content, content)
    assert.equal(current.content_revision, revision + 1)
    assert.equal(current.metadata?.generated_questions?.length ?? 0, 0)
    assert.deepEqual(indexes(), edited)
    assert.equal(db.prepare("SELECT count(*) n FROM task_pending_ops WHERE scope_id=? AND op='index_questions'").get(doc.id).n, 0)
    console.log('Concurrent chunk edit and question indexes passed')

    const count = () => db.prepare('SELECT pending_subtasks_count n FROM knowledges WHERE id=?').get(doc.id).n
    await race('late-summary', path + '/regenerate-summary', async () => {
      await api('POST', path + '/reparse', { process_config: { ...config, summary_enabled: true } })
      await until(async () => {
        const result = await detail()
        return result.parse_status === 'completed' && result.summary_status === 'completed' && count() === 0
      }, 'Reparse did not publish a new summary')
      assert.equal((await detail()).description, '重新解析后的摘要')
      // Emulate two outstanding tasks on the replacement generation.
      db.prepare('UPDATE knowledges SET pending_subtasks_count=2 WHERE id=?').run(doc.id)
      edited = indexes()
    }, /summary refresh superseded/)
    const result = await detail()
    assert.equal(result.description, '重新解析后的摘要')
    assert.equal(result.summary_status, 'completed')
    assert.equal(count(), 2)
    assert.deepEqual(indexes(), edited)
    const summaries = (await api('GET', chunks + '?chunk_type=summary')).data
    assert.equal(summaries.length, 1)
    assert.match(summaries[0].content, /重新解析后的摘要/)
    console.log('Stale summary after reparse passed')
  } finally { db.close() }
}

async function restartDuringIndex(redisAddr) {
  const mode = redisAddr ? 'redis' : 'local'
  const launch = () => {
    const child = spawn(exe, [], { cwd: temp, stdio: 'ignore', env: {
      ...env, SYSTEM_AES_KEY: keys[0], REDIS_ADDR: redisAddr,
      STREAM_MANAGER_TYPE: redisAddr ? 'redis' : 'memory',
    } })
    return { child, exited: once(child, 'close') }
  }
  const healthy = () => until(() => fetch(origin + '/health').then(r => r.ok, () => false), 'Server unavailable')
  let app = launch()
  try {
    await healthy()
    const api = await login()
    const source = await channel(api, 'recovery', 'restart-' + mode + '/v1')
    const { data: embedding } = await api('POST', '/models', {
      name: 'fixed', type: 'Embedding', channel_id: source.id,
      parameters: { embedding_parameters: { dimension: 768 } },
    }, 201)
    const { data: chat } = await api('POST', '/models', { name: 'table', type: 'KnowledgeQA', channel_id: source.id }, 201)
    const { data: kb } = await api('POST', '/knowledge-bases', {
      name: 'restart-' + mode, embedding_model_id: embedding.id, summary_model_id: chat.id,
    }, 201)
    const file = new FormData()
    file.append('file', new File(['日期,水位\n星期一,2\n星期二,3\n'], mode + '.csv', { type: 'text/csv' }))
    file.append('process_config', JSON.stringify({ summary_enabled: false }))
    const paused = once(mock, 'message', { signal: AbortSignal.timeout(30000) })
    const { data: doc } = await api('POST', '/knowledge-bases/' + kb.id + '/knowledge/file', file)
    assert.equal((await paused)[0], '/restart-' + mode + '/v1/embeddings')
    app.child.kill('SIGKILL')
    assert.equal((await app.exited)[1], 'SIGKILL')
    const db = new DatabaseSync(env.DB_PATH)
    const job = "SELECT op, claim_epoch FROM task_pending_ops WHERE scope_id=? AND task_type='datatable:summary'"
    let previous
    try {
      previous = db.prepare(job).get(doc.id)
      assert.equal(previous.op, 'running')
      assert.equal(db.prepare("SELECT count(*) n FROM chunks WHERE knowledge_id=? AND chunk_type IN ('table_summary','table_column')").get(doc.id).n, 0)
      // Only the dead worker's timestamps are advanced in the private database.
      if (redisAddr) db.prepare("UPDATE task_pending_ops SET claimed_at=datetime('now','-6 minutes') WHERE scope_id=? AND op='running'").run(doc.id)
      db.prepare("UPDATE knowledge_version_maintenance SET next_run_at=datetime('now','-1 minute') WHERE knowledge_id=?").run(doc.id)
    } finally { db.close() }
    app = launch()
    await healthy()
    const check = await login()
    await until(async () => {
      const { data } = await check('GET', '/knowledge/' + doc.id)
      assert.notEqual(data.parse_status, 'failed', 'Restart discarded the pending document')
      return data.parse_status === 'completed'
    }, 'Document recovery timed out', 550)
    const { data: chunks } = await check('GET', '/chunks/' + doc.id + '?chunk_type=table_summary&chunk_type=table_column')
    assert.deepEqual(chunks.map(c => c.chunk_type).sort(), ['table_column', 'table_summary'])
    assert(chunks.every(c => c.status === 2 && c.content.includes('恢复后的表格索引')))
    const result = new DatabaseSync(env.DB_PATH, { readOnly: true })
    try {
      const rows = result.prepare(job).all(doc.id)
      assert.equal(rows.length, 1)
      assert.equal(rows[0].op, 'done')
      assert.equal(rows[0].claim_epoch, previous.claim_epoch + 1)
      assert.equal(result.prepare('SELECT pending_subtasks_count n FROM knowledges WHERE id=?').get(doc.id).n, 0)
      await until(() => !result.prepare('SELECT id FROM knowledge_version_maintenance WHERE knowledge_id=?').get(doc.id), 'Staged indexes not reclaimed', 380)
    } finally { result.close() }
    console.log(mode, 'crash recovery passed')
    if (redisAddr) await checkRedisDisconnect(check, kb.id)
    else await checkDocumentConflicts(check)
  } finally {
    app.child.kill('SIGTERM')
    await app.exited
  }
}

const readerBase = 'http://' + host + ':' + process.env.E2E_MOCK_PORT

async function checkReaderSettings(api) {
  const list = () => api('GET', '/system/parser-engines')
  const switchTo = path => api('POST', '/system/docreader/reconnect', { addr: readerBase + path })
  assert.equal((await list()).docreader_addr, readerBase + '/initial')
  const switched = await switchTo('/new-reader/')
  assert.equal(switched.code, 0)
  assert.equal(switched.docreader_transport, 'http')
  assert.equal(switched.docreader_addr, readerBase + '/new-reader')
  const failed = await switchTo('/offline')
  assert.equal(failed.code, 1)
  assert(!JSON.stringify(failed).includes('private-error'))
  const active = await list()
  assert.equal(active.connected, true)
  assert.equal(active.docreader_addr, switched.docreader_addr)
  const db = new DatabaseSync(env.DB_PATH, { readOnly: true })
  try {
    const audit = db.prepare("SELECT details FROM audit_logs WHERE action='system.docreader_reconnect'")
    await until(() => audit.all().length > 0, 'Missing reconnect audit')
    const rows = audit.all()
    assert.equal(rows.length, 1)
    assert(!Buffer.from(rows[0].details).toString().includes('new-reader'))
  } finally { db.close() }
  await checkReaderAccess(api)
  await checkSharedParser(api)
  console.log('DocReader reconnect, audit and parse settings passed')
}

async function checkReaderAccess(api) {
  const post = (path, data, headers = {}) => fetch(origin + '/api/v1' + path, {
    method: 'POST', headers: { 'Content-Type': 'application/json', ...headers },
    body: JSON.stringify(data), signal: AbortSignal.timeout(10000),
  })
  const member = { email: 'reader@example.test', password: user.password }
  assert((await post('/auth/register', { ...member, username: 'ReaderTest' })).ok)
  const { token } = await (await post('/auth/login', member)).json()
  assert(token)
  await checkResourceDiscovery(api, token)
  const reconnect = headers => post('/system/docreader/reconnect', { addr: readerBase + '/initial' }, headers)
  assert.equal((await reconnect({ Authorization: 'Bearer ' + token })).status, 403)
  const path = '/system/admin/api-keys'
  for (const [capability, status] of [['manage_models', 403], ['manage_vector_stores', 200]]) {
    const { data: key } = await api('POST', path, { name: 'reader-' + capability, capabilities: [capability] }, 201)
    try {
      assert(key.token && key.id)
      const result = await reconnect({ 'X-API-Key': key.token })
      assert.equal(result.status, status, capability)
      const body = await result.json()
      assert(!JSON.stringify(body).includes(key.token))
      if (status === 200) assert.equal(body.code, 0)
      const active = await api('GET', '/system/parser-engines')
      assert.equal(active.docreader_addr, readerBase + (status === 200 ? '/initial' : '/new-reader'))
      if (status === 200) {
        const db = new DatabaseSync(env.DB_PATH, { readOnly: true })
        try {
          const audit = db.prepare("SELECT details FROM audit_logs WHERE action='system.docreader_reconnect'")
          await until(() => audit.all().length >= 2, 'Missing platform reconnect audit')
          const rows = audit.all().map(row => JSON.parse(Buffer.from(row.details).toString()))
          assert.equal(rows.length, 2)
          assert.equal(rows.filter(row => row.api_key_id === key.id).length, 1)
        } finally { db.close() }
      }
    } finally { await api('DELETE', path + '/' + key.id) }
  }
  console.log('Reader role checks and platform audit passed')
}

async function checkResourceDiscovery(api, memberToken) {
  const { data: kb } = await api('POST', '/knowledge-bases', { name: 'discovery' }, 201)
  try {
    const source = await api('POST', '/datasource', {
      knowledge_base_id: kb.id, type: 'rss', name: 'feed', status: 'paused',
      config: { settings: { feed_urls: readerBase + '/source.xml' }, resource_ids: [] },
    }, 201)
    const path = '/api/v1/datasource/' + source.id + '/resources'
    const { token } = await api('POST', '/auth/login', user)
    const list = (query, bearer = token) => fetch(origin + path + query, {
      headers: { Authorization: 'Bearer ' + bearer }, signal: AbortSignal.timeout(10000),
    })
    const legacy = await (await list('')).json()
    assert(Array.isArray(legacy))
    assert.equal(legacy[0].name, 'Observatory')
    for (const query of ['?page_size=101', '?page_size=50']) assert.equal((await list(query)).status, 400)
    const denied = await list('', memberToken)
    assert([403, 404].includes(denied.status))
    assert(!(await denied.text()).includes('Observatory'))
    console.log('Resource discovery compatibility passed')
  } finally { await api('DELETE', '/knowledge-bases/' + kb.id, undefined, [200, 202]) }
}

async function checkSharedParser(api) {
  const source = await channel(api, 'ocr')
  const { data: embedding } = await api('POST', '/models', {
    name: 'fixed', type: 'Embedding', channel_id: source.id,
    parameters: { embedding_parameters: { dimension: 768 } },
  }, 201)
  const image = readFileSync(join(root, 'docreader/testdata/images/test_text.png'))
  const pages = ['<< /Type /Catalog /Pages 2 0 R >>', '<< /Type /Pages /Kids [3 0 R] /Count 1 >>',
    '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << >> >>']
  let file = '%PDF-1.4\n'
  const offsets = pages.map((page, i) => {
    const offset = file.length
    file += (i + 1) + ' 0 obj\n' + page + '\nendobj\n'
    return String(offset).padStart(10, '0') + ' 00000 n \n'
  })
  const xref = file.length
  file += 'xref\n0 4\n0000000000 65535 f \n' + offsets.join('') +
    'trailer\n<< /Size 4 /Root 1 0 R >>\nstartxref\n' + xref + '\n%%EOF\n'
  let active = 0, peak = 0, received = 0
  const server = httpServer(async (req, res) => {
    if (req.method !== 'POST' || req.url !== '/layout-parsing') return res.writeHead(405).end()
    req.resume()
    received++
    peak = Math.max(peak, ++active)
    await delay(1500)
    active--
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify({ errorCode: 0, result: { layoutParsingResults: [{ markdown: { text: '验潮记录已经归档。' } }] } }))
  }).listen(0, host)
  await once(server, 'listening')
  const upload = async name => {
    const { data: kb } = await api('POST', '/knowledge-bases', { name, embedding_model_id: embedding.id }, 201)
    const form = new FormData()
    if (name === 'east-1') {
      const png = new FormData()
      png.append('file', new File([image], 'station.png', { type: 'image/png' }))
      const rejected = await api('POST', '/knowledge-bases/' + kb.id + '/knowledge/file', png, 400)
      assert.match(rejected.error.message, /视觉模型|VLM|vision|multimodal/i)
    }
    form.append('file', new File([file], name + '.pdf', { type: 'application/pdf' }))
    form.append('process_config', JSON.stringify({ summary_enabled: false,
      parser_engine_rules: [{ file_types: ['pdf'], engine: 'paddleocr_vl' }] }))
    const { data: doc } = await api('POST', '/knowledge-bases/' + kb.id + '/knowledge/file', form)
    await until(async () => {
      const { data } = await api('GET', '/knowledge/' + doc.id)
      assert.notEqual(data.parse_status, 'failed', data.error_message)
      return data.parse_status === 'completed'
    }, 'OCR timeout')
    const { data: chunks } = await api('GET', '/chunks/' + doc.id)
    assert(chunks.some(row => row.content.includes('验潮记录已经归档')))
  }
  const key = '/system/admin/settings/docparse.max_concurrency'
  try {
    await api('PUT', '/system/admin/parser-config', { paddleocr_vl_endpoint: 'http://' + host + ':' + server.address().port })
    await api('PUT', '/system/admin/settings/model.max_concurrency', { value: 0 })
    assert.equal((await api('GET', key)).value, 3)
    for (const value of [1, 0]) {
      assert.equal((await api('PUT', key, { value })).value, value)
      assert.equal((await api('GET', key)).value, value)
      peak = received = 0
      const results = await Promise.allSettled([upload('east-' + value), upload('west-' + value)])
      for (const result of results) if (result.status === 'rejected') throw result.reason
      assert.equal(received, 2)
      assert.equal(peak, value === 1 ? 1 : 2)
      console.log('Shared parser limit', value, 'peak', peak)
    }
    await api('DELETE', key)
    await api('DELETE', '/system/admin/settings/model.max_concurrency')
    await api('PUT', '/system/admin/parser-config', {})
    assert.equal((await api('GET', key)).value, 3)
  } finally { server.close() }
}

async function cycle(index, redisAddr) {
  const child = spawn(exe, [], { cwd: temp, env: { ...env, SYSTEM_AES_KEY: keys[index],
    ...(index === 0 && { DOCREADER_ADDR: readerBase + '/initial', DOCREADER_TRANSPORT: 'http', WEKBGO_DOCPARSE_MAX_CONCURRENCY: '3' }),
    REDIS_ADDR: redisAddr, STREAM_MANAGER_TYPE: redisAddr ? 'redis' : 'memory' } })
  const exited = once(child, 'close')
  let log = ''
  for (const stream of [child.stdout, child.stderr]) stream.on('data', data => { log += data })
  const timer = setTimeout(() => child.kill('SIGKILL'), 75000)
  try {
    await until(async () => {
      assert.equal(child.exitCode, null, 'Process exited before service became healthy')
      return fetch(origin + '/health', { signal: AbortSignal.timeout(1000) }).then(r => r.ok, () => false)
    }, 'Health check timed out')
    const api = await login()
    if (!modelID) {
      const source = await channel(api, 'restart')
      const { data } = await api('POST', '/models', { name: 'chat', type: 'KnowledgeQA', channel_id: source.id }, 201)
      modelID = data.id
      delete process.env.E2E_REGISTER
      delete env.WEKBGO_BOOTSTRAP_SYSTEM_ADMIN_EMAIL
    }
    const result = await api('POST', '/initialization/remote/check', { modelId: modelID })
    assert.equal(result.data.available, true, 'Stored channel unavailable after restart')
    if (redisAddr) assert.equal(new Set(log.match(/asynq [a-z]+-pool server starting/g)).size, 6)
    if (index === 0) {
      await checkReaderSettings(api)
      await slowUpload(api)
    }
    const force = index === keys.length - 1
    let pending
    if (force) {
      pending = connect(Number(env.SERVER_PORT), host)
      await once(pending, 'connect')
      pending.on('error', () => {})
      pending.write('POST /api/v1/auth/login HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{')
      await delay(150)
    }
    const start = Date.now()
    child.kill('SIGTERM')
    if (force) {
      await until(() => log.includes('starting server shutdown'), 'First signal ignored')
      child.kill('SIGINT')
    }
    const [code, signal] = await exited
    pending?.destroy()
    assert.equal(log.includes('Received second signal'), force)
    assert.equal(signal, null)
    assert.equal(code, 0)
    assert(Date.now() - start < 30000, 'Shutdown exceeded the shared deadline')
    assert(log.includes('Server has exited'))
    assert(!/Worker shutdown deadline reached|Errors occurred during resource cleanup/.test(log))
    if (!force) assert(!log.includes('Server forced to shutdown'))
    assert(!log.includes(keys[index]) && !log.includes('fixture-a'))
    console.log('Restart', index + 1, redisAddr ? 'Redis' : 'local', 'shutdown ms', Date.now() - start)
  } finally {
    clearTimeout(timer)
    if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL')
    await exited
  }
}

try {
  cpSync(join(root, 'config'), join(temp, 'config'), { recursive: true })
  execFileSync('go', ['build', '-mod=readonly', '-tags', 'sqlite_fts5', '-o', exe, './cmd/server'], { cwd: root, stdio: 'inherit' })
  mock = spawn(process.execPath, [join(root, 'tests/e2e/mock-model/server.mjs')], {
    env: { E2E_MOCK_PORT: process.env.E2E_MOCK_PORT }, stdio: ['ignore', 'inherit', 'inherit', 'ipc'],
  })
  redis = docker('run', '-d', '-p', host + '::6379', 'redis:7.0-alpine')
  assert.match(redis, /^[a-f0-9]{64}$/)
  const addr = host + ':' + docker('port', redis, '6379/tcp').split(':').pop()
  await checkLimit(addr)
  for (let i = 0; i < keys.length; i++) await cycle(i, i % 2 ? addr : '')
  await restartDuringIndex('')
  await restartDuringIndex(addr)
} finally {
  if (mock) mock.kill()
  if (/^[a-f0-9]{64}$/.test(redis)) docker('rm', '-fv', redis)
  rmSync(temp, { recursive: true, force: true })
}
