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
const header = join(include, 'sqlite3.h')
const windows = process.platform === 'win32'
if (windows && process.arch === 'x64') {
  const python = process.env.WEKBGO_BUILD_PYTHON || join(process.env.LOCALAPPDATA, 'Programs/DeepSeek Harness/resources/runtime/primary-runtime/dependencies/python/python.exe')
  const reader = join(import.meta.dirname, 'bin', 'reader')
  rmSync(reader, { recursive: true, force: true })
  const wheels = process.env.WEKBGO_READER_WHEELS
  execFileSync(python, ['-I', '-m', 'pip', 'install', '--disable-pip-version-check', '--only-binary=:all:', '--require-hashes', '--no-compile', '--no-deps', '--upgrade',
    '--target', reader, ...(wheels ? ['--no-index', '--find-links', wheels] : []), '-r', join(import.meta.dirname, 'components/reader.txt')], { windowsHide: true, stdio: 'inherit' })
  rmSync(join(reader, 'bin'), { recursive: true, force: true })
  execFileSync(python, ['-I','-B','-c', 'import sys; assert sys.version_info[:2] == (3,12); sys.path.insert(0,sys.argv[1]); import pypdf, pypdfium2, PIL.Image', reader], { windowsHide:true })
}
const command = join(root, 'cmd/wekbgo-harness')
const resource = join(command, 'manifest_windows.syso')
const object = join(include, 'manifest.syso')
mkdirSync(include)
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
