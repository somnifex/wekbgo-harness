import { execFileSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import assert from 'node:assert/strict'

const windows = process.platform === 'win32'
const password = randomBytes(24).toString('hex') + '@:/?#'
const dir = mkdtempSync(join(tmpdir(), 'wekbgo tls '))
const ca = join(dir, 'root.crt')
const docker = (...args) => execFileSync(windows ? 'wsl' : 'docker',
  windows ? ['-d', 'Debian', '--', 'docker', ...args] : args,
  { encoding: 'utf8', timeout: 120000, env: { ...process.env, POSTGRES_PASSWORD: password, WSLENV: 'POSTGRES_PASSWORD' } }).trim()

// The server certificate covers the IP only, so localhost tests hostname rejection.
const bootstrap = `set -eu
umask 077
cd /tmp
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=TestCA -keyout ca.key -out root.crt
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=UntrustedCA -keyout other.key -out other.crt
openssl req -newkey rsa:2048 -nodes -subj /CN=wekbgo -keyout server.key -out server.csr
echo 'subjectAltName=IP:127.0.0.1' > extensions
openssl x509 -req -in server.csr -CA root.crt -CAkey ca.key -CAcreateserial -days 1 -extfile extensions -out server.crt
chown postgres:postgres server.key server.crt
exec docker-entrypoint.sh postgres -c ssl=on -c ssl_cert_file=/tmp/server.crt -c ssl_key_file=/tmp/server.key`

let id
try {
  id = docker('run', '-d', '-p', '127.0.0.1::5432', '--entrypoint', 'sh',
    '-e', 'POSTGRES_DB=wekbgo_tls', '-e', 'POSTGRES_PASSWORD',
    'paradedb/paradedb:v0.25.11-pg17', '-c', bootstrap)
  assert.match(id, /^[a-f0-9]{64}$/)
  const port = docker('port', id, '5432/tcp').match(/^127[.]0[.]0[.]1:(\d+)$/)?.[1]
  assert(port)
  for (let i = 0; i < 60; i++) {
    try {
      docker('exec', id, 'pg_isready', '-h', '127.0.0.1', '-U', 'postgres', '-d', 'wekbgo_tls')
      break
    } catch (err) {
      if (i === 59 || err.status !== 2) throw err
    }
    await delay(1000)
  }
  writeFileSync(ca, docker('exec', id, 'cat', '/tmp/root.crt') + '\n')
  writeFileSync(ca + '.other', docker('exec', id, 'cat', '/tmp/other.crt') + '\n')
  execFileSync('go', ['test', '-mod=readonly', '-tags', 'sqlite_fts5', '-count=1', '-v',
    './internal/database', '-run', '^TestPostgresTLSIntegration$'], {
    cwd: new URL('../../', import.meta.url), stdio: 'inherit',
    env: { ...process.env, DB_PASSWORD: password, PGSSLROOTCERT: ca, WEKBGO_TLS_TEST_PORT: port },
  })
} finally {
  rmSync(dir, { recursive: true, force: true })
  if (/^[a-f0-9]{64}$/.test(id)) docker('rm', '-f', '-v', id)
}
