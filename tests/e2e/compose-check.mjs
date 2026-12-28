// Render independent configurations using only the example environment.
import { copyFileSync, mkdirSync, readFileSync, mkdtempSync, writeFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { execFileSync, spawnSync } from 'node:child_process'
import assert from 'node:assert/strict'

const root = new URL('../../', import.meta.url)
const template = readFileSync(new URL('docker-compose.yml', root), 'utf8').replaceAll('\r', '')
const env = readFileSync(new URL('.env.example', root), 'utf8').replaceAll('\r', '')
const cwd = mkdtempSync(join(tmpdir(), 'wekbgo-compose-'))
const project = (file = template, config = env) => {
  writeFileSync(join(cwd, 'docker-compose.yml'), file)
  writeFileSync(join(cwd, '.env'), config)
  const output = execFileSync('docker', ['compose', '-p', 'wekbgo-render', '--profile', 'qdrant', 'config', '--format', 'json'], {
    cwd, encoding: 'utf8', stdio: 'pipe', env: { PATH: process.env.PATH, HOME: process.env.HOME },
  })
  return JSON.parse(output)
}
const render = (...args) => project(...args).services
function enable(...names) {
  let active = false
  return template.split('\n').map(line => {
    const match = /^  # ([a-z0-9-]+):$/.exec(line)
    if (match) active = names.includes(match[1])
    if (/^  [^ #]|^  # [^ ]+ |^[^ ]/.test(line)) active = false
    return active ? line.replace(/^  # /, '  ') : line
  }).join('\n')
}
try {
  const defaults = render()
  assert.equal(defaults.app.environment.STORAGE_TYPE, 'local')
  assert.equal(defaults.app.environment.NEO4J_ENABLE, 'false')
  assert.equal(defaults.docreader.init, true)
  assert.equal(defaults.docreader.image, defaults['docreader-auth-init'].image)
  for (const names of [['minio'], ['neo4j'], ['minio', 'neo4j'], ['milvus'], ['weaviate']]) {
    const services = render(enable(...names))
    for (const name of names) {
      assert(!defaults[name])
      assert(services[name].healthcheck)
      assert(services[name].volumes.length)
      if (name === 'weaviate') assert.equal(services[name].environment.ENABLE_TOKENIZER_GSE, 'true')
      if (name === 'milvus') assert.equal(services[name].environment.DEPLOY_MODE, 'STANDALONE')
    }
  }
  assert(!defaults['doris-fe'] && !defaults['doris-be'] && !defaults.app.networks['doris-network'])
  assert.equal(defaults.app.environment.SSRF_WHITELIST_EXTRA, 'qdrant,milvus,weaviate,doris-fe,doris-be,minio')
  const doris = (...names) => enable(...names, 'doris-network')
    .replace('# doris-be: {condition: service_healthy}', 'doris-be: {condition: service_healthy}')
    .replace('# - doris-network', '- doris-network')
    .replace(/^# (configs:|  doris-init:|    content: .*)$/gm, '$1')
  const config = env.replace(/^# (DORIS_)/gm, '$1').replace('RETRIEVE_DRIVER=', 'RETRIEVE_DRIVER=doris')
  const file = doris('doris-fe', 'doris-be')
  const { services, networks, configs } = project(file, config)
  const fe = services['doris-fe'], be = services['doris-be'], app = services.app
  const ip = service => service.networks['doris-network'].ipv4_address
  assert(networks['doris-network'].internal && Object.hasOwn(app.networks, 'doris-network'))
  assert.equal(networks['doris-network'].ipam.config[0].subnet, '172.29.86.0/24')
  assert.equal(fe.environment.FE_SERVERS, 'fe1:' + ip(fe) + ':9010')
  assert.equal(be.environment.FE_SERVERS, fe.environment.FE_SERVERS)
  assert.equal(be.environment.BE_ADDR, ip(be) + ':9050')
  assert.equal(be.depends_on['doris-fe'].condition, 'service_healthy')
  assert.equal(app.depends_on['doris-be'].condition, 'service_healthy')
  assert.equal(app.environment.RETRIEVE_DRIVER, 'doris')
  assert.equal(app.environment.DORIS_COMPAT_MODE, 'auto')
  assert.equal(app.environment.DORIS_DATABASE, be.environment.DORIS_DATABASE)
  assert(app.environment.SSRF_WHITELIST_EXTRA.split(',').includes(ip(be)))
  assert.equal(configs['doris-init'].content, 'CREATE DATABASE IF NOT EXISTS ' + be.environment.DORIS_DATABASE + ';')
  assert.equal(be.configs[0].target, '/docker-entrypoint-initdb.d/01-database.sql')
  assert(fe.volumes.length && be.volumes.length && fe.healthcheck && be.healthcheck)
  // SELECT 1 requires a running BE on Doris 4.1.0. The FE must become ready first.
  assert.equal(fe.healthcheck.test.at(-1), 'SHOW FRONTENDS')
  // Exercise the rendered health command with a local stub of the FE query.
  const health = be.healthcheck.test[1].replaceAll('$$', '$')
  const probe = (host, alive, database = 'wekbgo', httpStatus = '0') => spawnSync('sh', ['-c',
    'curl() { [ "$2" = "http://127.0.0.1:8040/api/health" ] || return 1; return "$HTTP_STATUS"; }\n' +
    'mysql() { [ "$4" = "--database=wekbgo" ] && [ "$7" = "SHOW BACKENDS" ] || return 1; ' +
    'printf "Host\\tLastHeartbeat\\tAlive\\tOther\\n%s\\t2026-01-01 00:00:00\\t%s\\ttrue\\n" "$HOST" "$ALIVE"; }\n' + health,
  ], { cwd, env: { PATH: process.env.PATH, HOST: host, ALIVE: alive, BE_ADDR: be.environment.BE_ADDR,
    DORIS_DATABASE: database, HTTP_STATUS: httpStatus } }).status
  assert.equal(probe(ip(be), 'true'), 0)
  assert.equal(probe(ip(be), 'false'), 1)
  assert.equal(probe(ip(fe), 'true'), 1)
  assert.equal(probe(ip(be), 'true', 'missing'), 1)
  assert.equal(probe(ip(be), 'true', 'wekbgo', '22'), 22)
  for (const name of ['doris-fe', 'doris-be']) {
    assert.throws(() => project(doris(name), config), /undefined service/)
  }
  const external = template.replace(/^  postgres:\n[\s\S]*?(?=^  redis:)/m, '').replace(/^      postgres:\n        condition: service_healthy$/m, '')
  assert(!render(external, env.replace('DB_HOST=postgres', 'DB_HOST=db.example.test')).postgres)
  const light = external.replace(/^  redis:\n[\s\S]*?(?=^  # 可选服务)/m, '').replace(/^      redis:\n        condition: service_started$/m, '').replace('# - sqlite-data:/data/db', '- sqlite-data:/data/db')
  const local = env.replace('DB_DRIVER=postgres', 'DB_DRIVER=sqlite').replace('REDIS_ADDR=redis:6379', 'REDIS_ADDR=')
    .replace(/^DB_PASSWORD=.*$/m, '')
  const sqlite = render(light, local)
  assert(!sqlite.redis && !sqlite.postgres)
  assert.equal(sqlite.app.environment.REDIS_ADDR, '')
  assert.equal(sqlite.app.environment.RETRIEVE_DRIVER, '')
  assert(sqlite.app.volumes.some(v => v.target === '/data/db' && !v.read_only))
  const legacy = render(template, env.replace('QDRANT_PUBLISH_PORT=16334', 'QDRANT_PORT=27334\nQDRANT_CLIENT_PORT=37334'))
  assert(legacy.qdrant.ports.some(p => p.target === 6334 && String(p.published) === '27334'))
  assert.equal(legacy.app.environment.QDRANT_PORT, '37334')
  assert.equal(defaults.app.environment.QDRANT_HOST, 'qdrant')
  assert.equal(defaults.app.environment.QDRANT_PORT, '6334')
  assert(defaults.qdrant.ports.some(p => p.target === 6334 && String(p.published) === '16334'))

  mkdirSync(join(cwd, 'scripts'))
  copyFileSync(new URL('scripts/check-env.sh', root), join(cwd, 'scripts/check-env.sh'))
  function checkEnv(file, config, failures = []) {
    project(file, config)
    const result = spawnSync('bash', ['scripts/check-env.sh'], {
      cwd, encoding: 'utf8', env: { PATH: process.env.PATH, HOME: process.env.HOME },
    })
    assert.equal(result.status, failures.length ? 1 : 0)
    for (const failure of failures) assert(result.stderr.includes(failure), failure)
    assert(!(result.stdout + result.stderr).includes('fixture-private'))
  }
  checkEnv(template, env)
  checkEnv(light, local)
  const enableSettings = prefix => env.replace(/^# ([A-Z][A-Z0-9_]*=)/gm, (line, key) =>
    key.startsWith(prefix.toUpperCase() + '_') ? key : line)
  for (const service of ['minio', 'neo4j', 'milvus', 'weaviate']) {
    const config = enableSettings(service)
    const configured = service === 'minio' ? config.replace('STORAGE_TYPE=local', 'STORAGE_TYPE=minio')
      : service === 'neo4j' ? config.replace('NEO4J_ENABLE=false', 'NEO4J_ENABLE=true')
        : config.replace('RETRIEVE_DRIVER=', 'RETRIEVE_DRIVER=' + service)
    checkEnv(enable(service), configured)
  }
  checkEnv(file, config)
  for (const driver of ['elasticsearch_v7', 'elasticsearch_v8', 'opensearch', 'qdrant', 'tencent_vectordb']) {
    const configured = enableSettings(driver.replace(/_v[78]$/, ''))
      .replace('RETRIEVE_DRIVER=', 'RETRIEVE_DRIVER=' + driver)
      .replace('TENCENT_VECTORDB_ADDR=', 'TENCENT_VECTORDB_ADDR=https://vectors.example.test')
      .replace('TENCENT_VECTORDB_USERNAME=', 'TENCENT_VECTORDB_USERNAME=fixture')
      .replace('TENCENT_VECTORDB_API_KEY=', 'TENCENT_VECTORDB_API_KEY=fixture-private')
    checkEnv(template, configured)
  }
  checkEnv(template, env.replace('STORAGE_TYPE=local', 'STORAGE_TYPE=minio').replace('NEO4J_ENABLE=false', 'NEO4J_ENABLE=true'),
    ['请先启用 Compose 中的 minio', '请先启用 Compose 中的 neo4j'])
  checkEnv(light, local.replace('RETRIEVE_DRIVER=', 'RETRIEVE_DRIVER=weaviate,qdrant') + '\nQDRANT_API_KEY=fixture-private\n',
    ['WEAVIATE_HOST 未设置', 'WEAVIATE_GRPC_ADDRESS 未设置', 'QDRANT_HOST 未设置'])
  console.log('Compose 渲染通过，覆盖默认服务、六种可选组合、外接主库、单机 SQLite 和 Qdrant 端口。')
} finally {
  rmSync(cwd, { recursive: true, force: true })
}
