import './model.js'
import { createHash } from 'node:crypto'
import { copyFileSync, mkdirSync, readFileSync, writeFileSync, unlinkSync, rmdirSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { join } from 'node:path'

const root = join(import.meta.dirname, '../..')
const target = join(import.meta.dirname, 'bin', 'wekbgo-harness' + (process.platform === 'win32' ? '.exe' : ''))
const sqlite = execFileSync('go', ['list', '-f', '{{.Dir}}', 'github.com/mattn/go-sqlite3'], { cwd: root, encoding: 'utf8' }).trim()
const include = join(import.meta.dirname, '.include')
mkdirSync(include)
const header = join(include, 'sqlite3.h')
try {
  copyFileSync(join(sqlite, 'sqlite3-binding.h'), header)
  const env = { ...process.env, CGO_ENABLED: '1', C_INCLUDE_PATH: include }
  execFileSync('go', ['build', '-trimpath', '-tags', 'sqlite_fts5,wekbgo_harness', '-o', target, './cmd/wekbgo-harness'], { env, cwd: root, stdio: 'inherit' })
} finally {
  unlinkSync(header)
  rmdirSync(include)
}
writeFileSync(target + '.sha256', createHash('sha256').update(readFileSync(target)).digest('hex') + '\n')
for (const file of ['LICENSE', 'LICENSE-WeKnora']) copyFileSync(join(root, file), join(import.meta.dirname, file))
