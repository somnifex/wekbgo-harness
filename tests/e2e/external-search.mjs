import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { cpSync, mkdtempSync, rmSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'

const windows = process.platform === 'win32'
const dir = fileURLToPath(new URL('.', import.meta.url))
const root = join(dir, '../..')
const host = '127.0.0.1'
const docker = (...args) => execFileSync(windows ? 'wsl' : 'docker',
  windows ? ['-d', 'Debian', '--', 'docker', ...args] : args, { encoding: 'utf8' }).trim()
const elasticsearch = version => ({
  image: 'elasticsearch:' + version, ports: [9200], health: '/_cluster/health',
  env: ['discovery.type=single-node', 'xpack.security.enabled=false', 'ES_JAVA_OPTS=-Xms512m -Xmx512m'],
  config: http => ({ ELASTICSEARCH_ADDR: 'http://' + host + ':' + http, ELASTICSEARCH_INDEX: 'test_library' }),
})
const engines = {
  elasticsearch_v7: elasticsearch('7.17.28'),
  elasticsearch_v8: elasticsearch('8.17.4'),
  opensearch: {
    image: 'opensearchproject/opensearch:2.19.1', ports: [9200], health: '/_cluster/health',
    env: ['discovery.type=single-node', 'DISABLE_INSTALL_DEMO_CONFIG=true', 'DISABLE_SECURITY_PLUGIN=true',
      'OPENSEARCH_JAVA_OPTS=-Xms512m -Xmx512m'],
    config: http => ({ OPENSEARCH_ADDR: 'http://' + host + ':' + http, OPENSEARCH_INDEX: 'test_library' }),
  },
  qdrant: {
    image: 'qdrant/qdrant:v1.18.1', ports: [6333, 6334], health: '/readyz',
    config: (_, grpc) => ({ QDRANT_HOST: host, QDRANT_PORT: grpc }),
  },
  weaviate: {
    image: 'semitechnologies/weaviate:1.28.4', ports: [8080, 50051], health: '/v1/.well-known/ready',
    env: ['DEFAULT_VECTORIZER_MODULE=none', 'ENABLE_TOKENIZER_GSE=true', 'CLUSTER_HOSTNAME=node1', 'AUTHENTICATION_ANONYMOUS_ACCESS_ENABLED=true'],
    config: (http, grpc) => ({ WEAVIATE_SCHEME: 'http', WEAVIATE_HOST: host + ':' + http, WEAVIATE_GRPC_ADDRESS: host + ':' + grpc }),
  },
  milvus: {
    image: 'milvusdb/milvus:v2.6.11', ports: [9091, 19530], health: '/healthz', args: ['milvus', 'run', 'standalone'],
    env: ['DEPLOY_MODE=STANDALONE', 'ETCD_USE_EMBED=true', 'ETCD_DATA_DIR=/var/lib/milvus/etcd', 'COMMON_STORAGETYPE=local'],
    config: (_, grpc) => ({ MILVUS_ADDRESS: host + ':' + grpc }),
  },
}

async function freePort() {
  const server = createServer().listen(0, host)
  await once(server, 'listening')
  const port = server.address().port
  server.close()
  await once(server, 'close')
  return String(port)
}

async function ready(port, path, child, id) {
  const url = 'http://' + host + ':' + port + path
  for (let i = 0; i < 90; i++) {
    if (child && child.exitCode !== null) throw new Error('Application exited with code ' + child.exitCode)
    const response = await fetch(url, { redirect: 'error', signal: AbortSignal.timeout(1500) }).catch(() => null)
    if (response?.ok) return
    if (id && i % 5 === 0 && docker('inspect', '-f', '{{.State.Running}}', id) !== 'true') {
      throw new Error('Search service exited before becoming ready')
    }
    await delay(1000)
  }
  throw new Error('Service failed to start at ' + url)
}

const secret = () => randomBytes(24).toString('hex')
const withRedis = process.argv.includes('--redis')
const recreate = process.argv.includes('--recreate')
const requested = process.argv.slice(2).filter(arg => !['--redis', '--recreate'].includes(arg))
const available = recreate ? ['weaviate', 'milvus'] : Object.keys(engines)
const drivers = requested.length ? requested : available
for (const name of drivers) assert(available.includes(name), 'Expected one of ' + available.join(', '))
const temp = mkdtempSync(join(tmpdir(), 'wekbgo-search-'))
const exe = join(temp, windows ? 'server.exe' : 'server')
const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => /^(PATH|TEMP|TMP|SYSTEMROOT|HOME|USERPROFILE)$/i.test(k)))

async function stop(child) {
  if (child && child.exitCode === null && child.signalCode === null) {
    const exited = once(child, 'exit')
    child.kill()
    await exited
  }
}

async function check(name) {
  const engine = engines[name]
  console.log('Testing', engine.image)
  const volume = recreate ? docker('volume', 'create') : ''
  let id, app, mock, redis
  const launch = (ports = []) => {
    const mount = '/var/lib/' + name
    id = docker('run', '-d', ...engine.ports.flatMap((p, i) => ['-p', host + ':' + (ports[i] || '') + ':' + p]),
      ...(recreate ? ['-v', volume + ':' + mount] : []),
      ...(recreate && name === 'weaviate' ? ['-e', 'PERSISTENCE_DATA_PATH=' + mount] : []),
      ...(engine.env || []).flatMap(k => ['-e', k]), engine.image, ...(engine.args || []))
    assert.match(id, /^[a-f0-9]{64}$/)
  }
  try {
    launch()
    const ports = engine.ports.map(p => docker('port', id, p + '/tcp').split(':').pop())
    await ready(ports[0], engine.health, null, id)
    let redisAddr = ''
    if (withRedis) {
      redis = docker('run', '-d', '-p', host + '::6379', 'redis:7.0-alpine')
      assert.match(redis, /^[a-f0-9]{64}$/)
      redisAddr = host + ':' + docker('port', redis, '6379/tcp').split(':').pop()
    }
    const mockPort = await freePort()
    mock = spawn(process.execPath, [join(dir, 'mock-model/server.mjs')], {
      env: { ...env, E2E_MOCK_PORT: mockPort }, windowsHide: true, stdio: 'inherit',
    })
    const port = await freePort()
    app = spawn(exe, [], { cwd: temp, windowsHide: true, stdio: 'inherit', env: {
      ...env, ...engine.config(...ports), SERVER_HOST: host, SERVER_PORT: port,
      DB_DRIVER: 'sqlite', DB_PATH: join(temp, name + '.db'), RETRIEVE_DRIVER: name,
      JWT_SECRET: secret(), SYSTEM_AES_KEY: secret().slice(0, 32), GIN_MODE: 'release', LOG_LEVEL: 'error',
      STORAGE_TYPE: 'local', LOCAL_STORAGE_BASE_DIR: join(temp, name), SSRF_WHITELIST_EXTRA: host,
      WEKBGO_BOOTSTRAP_SYSTEM_ADMIN_EMAIL: 'admin@example.test', STREAM_MANAGER_TYPE: withRedis ? 'redis' : 'memory',
      NEO4J_ENABLE: 'false', REDIS_ADDR: redisAddr, REDIS_DB: '0', DOCREADER_ADDR: '', AUTO_INIT_DB: 'true',
    } })
    await ready(port, '/health', app)
    const password = secret()
    const runTests = phase => execFileSync(process.execPath, ['node_modules/@playwright/test/cli.js', 'test', 'retrieval.spec.mjs', ...(withRedis && phase !== 'write' ? ['faq.spec.mjs', 'document.spec.mjs', 'table.spec.mjs'] : []),
      '--grep-invert', '浏览器', '--output', join(temp, 'results')], {
      cwd: dir, stdio: 'inherit', env: { ...env, E2E_PASSWORD: password, E2E_LOCAL_PORT: port,
        E2E_RECALL_PHASE: phase, E2E_RECALL_FILE: join(temp, name + '.json'),
        E2E_MOCK_PORT: mockPort, E2E_REGISTER: '1', E2E_SEARCH_ENGINE: name, E2E_INDEX_PORT: ports[0] },
    })
    if (recreate) {
      runTests('write')
      docker('stop', '-t', '45', id)
      docker('rm', '-v', id)
      id = undefined
      launch(ports)
      await ready(ports[0], engine.health, null, id)
    }
    runTests(recreate ? 'read' : '')
    if (redis) {
      const queues = docker('exec', redis, 'redis-cli', '--scan', '--pattern', 'asynq:*')
      assert(queues.length > 0, 'No Redis task queue activity')
    }
  } finally {
    await stop(app)
    await stop(mock)
    if (id) docker('rm', '-fv', id)
    if (redis) docker('rm', '-fv', redis)
    if (volume) docker('volume', 'rm', volume)
  }
}

try {
  cpSync(join(root, 'config'), join(temp, 'config'), { recursive: true })
  execFileSync('go', ['build', '-mod=readonly', '-tags', 'sqlite_fts5', '-o', exe, './cmd/server'], { cwd: root, stdio: 'inherit' })
  for (const name of drivers) await check(name)
} finally {
  rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 })
}
