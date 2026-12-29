import { promisify } from 'node:util'
import { once } from 'node:events'
import { execFile, spawn } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { mkdir, readFile, rename, unlink, writeFile } from 'node:fs/promises'
import { dirname, isAbsolute, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const executable = 'wekbgo-harness' + (process.platform === 'win32' ? '.exe' : '')
const bin = fileURLToPath(new URL('../bin/' + executable, import.meta.url))
// 桌面宿主的启动目录可能属于旧安装或另一个用户，不让子进程依赖它。
const launch = program => ({ cwd: dirname(program), windowsHide: true, shell: false })
const MAX_FRAME = 24 * 1024 * 1024

// 管理页只展示固定的诊断，不透传系统路径、命令行和子进程输出。
export class ProgramError extends Error {}

export function nativeEnvironment(env, windowsCompatibility = false) {
  if (process.platform !== 'win32' || !windowsCompatibility) return env
  return { ...env, __COMPAT_LAYER: 'WIN8RTM' }
}

function runtimeFailure(stderr) {
  // Go 在进入 main 之前也可能退出，不能将原始堆栈、参数或文件名回传给客户端。
  const exception = stderr.match(/^Exception (0x[0-9a-f]{8})\b/im)
  if (exception) return 'Windows 异常 ' + exception[1]
  const errno = stderr.match(/\berrno=(\d{1,10})\b/)
  const detail = errno ? '，系统错误 ' + errno[1] : ''
  if (/out of memory|cannot allocate memory|VirtualAlloc|failed to reserve/i.test(stderr)) return '运行时内存分配失败' + detail
  if (/newosproc|failed to create new OS thread/.test(stderr)) return '运行时无法创建线程' + detail
  if (/dll not found|LoadLibraryExW failed/i.test(stderr)) return '运行时无法加载系统库' + detail
  if (/^panic:/m.test(stderr)) return 'Go 程序异常（panic）' + detail
  if (/^fatal error:/m.test(stderr)) return 'Go 运行时异常（fatal error）' + detail
  return '程序在就绪前异常退出，未识别到运行时错误' + detail
}

export function startupFailure(stage, code, stderr = '') {
  let id = 'UNKNOWN'
  if (Number.isInteger(code)) {
    const value = code >>> 0
    id = value >= 0x80000000 ? '0x' + value.toString(16).toUpperCase() : String(value)
  } else if (typeof code === 'string' && /^E[A-Z0-9_]{1,30}$/.test(code)) id = code
  const reason = id === '2' ? runtimeFailure(stderr) : {
    EACCES: '系统拒绝执行，请核对当前账号的执行权限', EPERM: '系统拒绝执行，请检查应用控制记录',
    ENOENT: '未找到程序或启动目录，请重新安装插件', ETIMEDOUT: '程序未及时响应',
    '0xC0000135': '系统找不到所需的动态链接库', '0xC0000139': '系统找不到所需的函数入口',
    '0xC000007B': '程序或依赖库的格式与系统不兼容', '0xC000001D': '处理器不支持所需指令',
    '0xC0000005': '程序发生内存访问异常', '0xC0000142': '动态链接库初始化失败',
    10: '请检查知识库路径和索引目录中的链接', 11: '无法访问本地文件，请检查目录和模型文件权限',
    12: '请检查向量模型配置和 .wekbgo 索引是否可用', 13: '无法打开知识库目录',
    0: '程序在就绪前退出，请确认已完整升级插件',
  }[id]
  return new ProgramError(stage + '失败（' + id + '）' + (reason ? '：' + reason : '，请检查系统应用程序日志'))
}

async function verifiedProgram() {
  let digest, bytes
  try {
    digest = await readFile(bin + '.sha256', 'utf8')
    bytes = await readFile(bin)
  } catch (err) {
    if (err.code === 'ENOENT') throw new ProgramError('缺少知识库程序或校验文件。请安装完整的 .tgz 插件包，或在插件源码目录运行 npm run build')
    throw new ProgramError('无法读取知识库程序或校验文件，请检查插件目录的读取权限')
  }
  const sha = createHash('sha256').update(bytes).digest('hex')
  if (sha !== digest.trim()) {
    throw new ProgramError('知识库程序校验失败，请重新安装完整的 .tgz 插件包')
  }
  if (process.platform !== 'win32') return bin

  // Windows 会占用运行中的 EXE 和工作目录。按内容复用独立副本，让 pnpm 可以替换插件目录。
  const base = process.env.LOCALAPPDATA
  if (!base || !isAbsolute(base)) throw new ProgramError('无法定位本机应用数据目录，请检查 LOCALAPPDATA')
  const dir = join(base, 'WeKBGo-Harness', 'runtime', sha)
  const program = join(dir, executable)
  const matches = async () => {
    try { return bytes.equals(await readFile(program)) }
    catch (err) { if (err.code === 'ENOENT') return false; throw err }
  }
  try {
    if (await matches()) return program
    await mkdir(dir, { recursive: true })
    const staging = join(dir, randomUUID() + '.tmp')
    try {
      await writeFile(staging, bytes, { flag: 'wx' })
      await rename(staging, program)
    } catch (err) {
      // 并发启动时，另一实例可能已经安装并占用了同一程序。
      await unlink(staging).catch(() => {})
      if (!await matches()) throw err
      return program
    }
    if (!await matches()) throw new Error()
    return program
  } catch {
    throw new ProgramError('无法准备知识库运行副本，请检查本机应用数据目录的读写权限和可用空间')
  }
}

export async function checkLayout(env, signal) {
  const program = await verifiedProgram()
  const { WEKBGO_WINDOWS_COMPATIBILITY, ...checkEnv } = env
  const native = nativeEnvironment(checkEnv, WEKBGO_WINDOWS_COMPATIBILITY === '1')
  try { await promisify(execFile)(program, ['--check-layout'], { ...launch(program), env: native, timeout: 35000, signal }) }
  catch { throw new Error('请检查本地布局模型及 ONNX Runtime') }
}

export async function checkLayoutService(host, { url, ref, windowsCompatibility }, signal) {
  const env = { SYSTEMROOT: process.env.SYSTEMROOT, WEKBGO_LAYOUT_URL: url }
  if (ref) {
    const key = (await host.credentials?.resolve(ref))?.value
    if (!key) throw new Error('找不到所选凭据')
    env.WEKBGO_LAYOUT_KEY = key
  }
  const program = await verifiedProgram()
  const native = nativeEnvironment(env, windowsCompatibility === true)
  await promisify(execFile)(program, ['--check-layout-service'], { ...launch(program), env: native, timeout: 35000, signal })
}

export async function startWorker(env) {
  const program = await verifiedProgram()
  const { WEKBGO_WINDOWS_COMPATIBILITY, ...workerEnv } = env
  const native = nativeEnvironment(workerEnv, WEKBGO_WINDOWS_COMPATIBILITY === '1')
  let worker, diagnostic = ''
  const collect = chunk => { if (diagnostic.length < 4096) diagnostic += chunk.toString('utf8', 0, 4096 - diagnostic.length) }
  try {
    worker = new Worker(spawn(program, [], { ...launch(program), env: native, stdio: ['pipe', 'pipe', 'pipe'] }))
    worker.child.stderr.on('data', collect)
    worker.child.stderr.on('error', () => {})
    await once(worker.child, 'spawn')
  } catch (err) {
    throw startupFailure('知识库程序启动', err.code)
  }
  // spawn 只表示系统已创建进程；打开目录、加载模型和索引后才能接收请求。
  try {
    if (await worker.request('kb_ready', {}, undefined, 30000) !== true) throw new Error()
  } catch (err) {
    await worker.dispose()
    throw startupFailure('知识库初始化', err.message === '知识库请求超时' ? 'ETIMEDOUT' : worker.child.exitCode, diagnostic)
  } finally {
    worker.child.stderr.off('data', collect).resume()
    diagnostic = ''
  }
  return worker
}

export class Worker {
  pending = new Map()
  closed = false
  fragments = []
  frameBytes = 0

  constructor(child) {
    this.child = child
    child.stdout.setEncoding('utf8')
    child.stdout.on('data', data => this.receive(data))
    child.stdout.on('error', () => this.dispose())
    child.stdout.on('end', () => this.dispose())
    child.stdout.on('close', () => this.dispose())
    child.stdin.on('error', () => this.dispose())
    child.on('error', () => this.dispose())
    child.once('close', () => this.dispose())
  }

  receive(data) {
    // 只扫描新到的片段，避免大响应每次拆包都重新拼接并扫描整帧。
    while (data && !this.closed) {
      const n = data.indexOf('\n')
      const part = n < 0 ? data : data.slice(0, n)
      this.frameBytes += Buffer.byteLength(part)
      if (this.frameBytes > MAX_FRAME) return this.dispose()
      this.fragments.push(part)
      if (n < 0) return
      const line = this.fragments.join('')
      this.fragments.length = this.frameBytes = 0
      data = data.slice(n + 1)
      let msg
      try { msg = JSON.parse(line) } catch { return this.dispose() }
      if (msg?.v !== 1 || typeof msg.id !== 'string' || ['result','error','progress'].filter(key => Object.hasOwn(msg,key)).length !== 1) return this.dispose()
      const task = this.pending.get(msg.id)
      if (!task) continue // 取消后可能仍收到原请求的终态。
      if (msg.progress) {
        try { task.progress?.(msg.progress) } catch { task.cancel() }
        continue
      }
      if (Object.hasOwn(msg, 'error')) {
        const code = msg.error?.code
        if (code === 'PARSE_BUDGET') {
          const page = msg.error.reviewPage
          const error = new Error('解析预算已用尽')
          error.code = code
          if (Number.isSafeInteger(page) && page > 0) error.reviewPage = page
          task.reject(error)
          continue
        }
        const reason = {
          PDF_PASSWORD: 'PDF 需要打开密码，请提供可直接打开的副本', READER_START_TIMEOUT: '本地解析器启动超时，请检查组件',
          TOO_LARGE: '响应过大，请缩小范围或在本地打开原件', INDEX_FULL: '索引空间不足，请释放磁盘空间', CONFLICT: '版本冲突，请重新读取', NOT_FOUND: '未找到文件',
          BAD_PATH: '无效的知识库路径', CANCELLED: '已取消', BUSY: '知识库任务已满',
          OFFICE_MISSING: '旧版 Office 需要安装 LibreOffice',
          OFFICE_OUTPUT: '旧版 Office 转换结果无效，请检查格式或另存为新版文档',
          READER_TIMEOUT: '本地文档转换或识别超时，可从已完成页继续',
          FORMAT: '本地文档格式无效或解析进程中断，请检查原件和组件', LIMIT: '本地文档超出解析容量，请拆分后重试',
          CHECKPOINT: '页面断点不可用，请检查磁盘空间并重试此文件',
        }[code]
        const local = code === 'MINERU_LOCAL' && /^本地 MinerU [^\r\n]{1,70}$/.test(msg.error.message) && msg.error.message
        task.reject(Object.assign(new Error(reason || local || '知识库操作失败'), { code }))
      } else task.resolve(msg.result)
    }
  }

  request(method, params, signal, timeout = 900000, progress) {
    signal?.throwIfAborted()
    if (this.closed) throw new Error('知识库进程已关闭')
    // Windows 管道中一次任务清单就可能超过 highWaterMark。限制实际排队字节，
    // 允许紧随清单的短记录及取消请求进入同一条有序管道。
    if (this.pending.size >= 16 || this.child.stdin.writableLength >= MAX_FRAME) throw new Error('知识库繁忙')
    const id = randomUUID()
    const frame = JSON.stringify({ v: 1, id, method, params, track: !!progress }) + '\n'
    if (Buffer.byteLength(frame) >= MAX_FRAME) throw new Error('请求超出限制')
    return new Promise((resolve, reject) => {
      const finish = done => value => {
        if (!this.pending.delete(id)) return
        signal?.removeEventListener('abort', abort)
        clearTimeout(timer)
        done(value)
      }
      const task = { progress, resolve: finish(resolve), reject: finish(reject) }
      let cancelling = false
      const abort = () => {
        if (cancelling || !this.pending.has(id)) return
        cancelling = true
        clearTimeout(timer)
        // 写入有可能已经提交。先等原生事务终态，避免将成功提交误报为已取消。
        if (progress && ['kb_reindex', 'kb_import', 'kb_update', 'kb_save'].includes(method)) {
          timer = setTimeout(() => task.reject(new Error('任务结果未知，请检查索引')), 10000)
        } else task.reject(signal?.reason || new Error('知识库请求超时'))
        if (!this.closed) {
          try { this.child.stdin.write(JSON.stringify({ v: 1, id: randomUUID(), method: 'cancel', params: { id } }) + '\n') }
          catch { this.dispose() }
        }
      }
      task.cancel = abort
      let timer = setTimeout(abort, timeout)
      this.pending.set(id, task)
      signal?.addEventListener('abort', abort, { once: true })
      try { this.child.stdin.write(frame) } catch { this.dispose() }
    })
  }

  dispose() {
    if (this.closed) return this.closing
    this.closed = true
    this.fragments.length = this.frameBytes = 0
    for (const task of this.pending.values()) task.reject(new Error('知识库连接中断，请核对变更'))
    const child = this.child
    // 先通过 EOF 让原生进程清理上传、解析器和数据库，再兜底终止无响应进程。
    if (child.pid && child.exitCode === null && !child.signalCode) {
      this.closing = new Promise(resolve => {
        const timer = setTimeout(() => child.kill(), 3000)
        timer.unref()
        child.once('close', () => { clearTimeout(timer); resolve() })
      })
    }
    if (!child.stdin.destroyed) child.stdin.end()
    return this.closing
  }
}
