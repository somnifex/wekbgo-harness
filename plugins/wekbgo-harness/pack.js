import './model.js'
import './build-client.mjs'
import { createHash } from 'node:crypto'
import { constants, copyFileSync, mkdirSync, readFileSync, writeFileSync, unlinkSync, rmSync, rmdirSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { join } from 'node:path'

const root = join(import.meta.dirname, '../..')
const target = join(import.meta.dirname, 'bin', 'wekbgo-harness' + (process.platform === 'win32' ? '.exe' : ''))
const sqlite = execFileSync('go', ['list', '-f', '{{.Dir}}', 'github.com/mattn/go-sqlite3'], { cwd: root, encoding: 'utf8' }).trim()
const include = join(import.meta.dirname, '.include')
mkdirSync(include)
const header = join(include, 'sqlite3.h')
const windows = process.platform === 'win32'
const command = join(root, 'cmd/wekbgo-harness')
const resource = join(command, 'manifest_windows.syso')
const object = join(include, 'manifest.syso')
let linked = false
try {
  copyFileSync(join(sqlite, 'sqlite3-binding.h'), header)
  if (windows) {
    // Go 自动链接包目录下的 .syso；清单显式采用宿主权限，不请求 UAC 提权。
    execFileSync('windres', ['-J', 'rc', '-O', 'coff', '-o', object], { cwd: command, input: '1 24 "app.manifest"\n' })
    copyFileSync(object, resource, constants.COPYFILE_EXCL)
    linked = true
  }
  const env = { ...process.env, CGO_ENABLED: '1', C_INCLUDE_PATH: include }
  execFileSync('go', ['build', '-trimpath', '-tags', 'sqlite_fts5,wekbgo_harness', '-o', target, './cmd/wekbgo-harness'], { env, cwd: root, stdio: 'inherit' })
} finally {
  if (linked) unlinkSync(resource)
  rmSync(object, { force: true })
  rmSync(header, { force: true })
  rmdirSync(include)
}
writeFileSync(target + '.sha256', createHash('sha256').update(readFileSync(target)).digest('hex') + '\n')
for (const file of ['LICENSE', 'LICENSE-WeKnora']) copyFileSync(join(root, file), join(import.meta.dirname, file))
