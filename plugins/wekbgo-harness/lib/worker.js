import { promisify } from 'node:util'
import { execFile, spawn } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'

const executable = 'wekbgo-harness' + (process.platform === 'win32' ? '.exe' : '')
const bin = fileURLToPath(new URL('../bin/' + executable, import.meta.url))
const MAX_FRAME = 24 * 1024 * 1024

async function verifyBinary() {
  const digest = await readFile(bin + '.sha256', 'utf8')
  if (createHash('sha256').update(await readFile(bin)).digest('hex') !== digest.trim()) {
    throw new Error('知识库程序校验失败')
  }
}

export async function checkLayout(env, signal) {
  await verifyBinary()
  try { await promisify(execFile)(bin, ['--check-layout'], { env, windowsHide: true, timeout: 35000, signal }) }
  catch { throw new Error('请检查本地布局模型及 ONNX Runtime') }
}

export async function checkLayoutService(host, { url, ref }, signal) {
  await verifyBinary()
  const env = { SYSTEMROOT: process.env.SYSTEMROOT, WEKBGO_LAYOUT_URL: url }
  if (ref) {
    const key = (await host.credentials?.resolve(ref))?.value
    if (!key) throw new Error('找不到所选凭据')
    env.WEKBGO_LAYOUT_KEY = key
  }
  await promisify(execFile)(bin, ['--check-layout-service'], { env, windowsHide: true, timeout: 35000, signal })
}

export async function checkDirectory(dir) {
  await verifyBinary()
  await promisify(execFile)(bin, ['--check-directory', dir], { windowsHide: true, timeout: 10000, env: { SYSTEMROOT: process.env.SYSTEMROOT } })
}

export async function startWorker(env) {
  await verifyBinary()
  return new Worker(spawn(bin, [], { env, windowsHide: true, shell: false, stdio: ['pipe', 'pipe', 'ignore'] }))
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
          INDEX_FULL: '索引空间不足，请释放磁盘空间', CONFLICT: '版本冲突，请重新读取', NOT_FOUND: '未找到文件',
          BAD_PATH: '无效的知识库路径', CANCELLED: '已取消', BUSY: '知识库任务已满',
          OFFICE_MISSING: '旧版 Office 需要安装 LibreOffice',
          OFFICE_OUTPUT: '旧版 Office 转换结果无效，请检查格式或另存为新版文档',
          READER_TIMEOUT: '本地文档转换或识别超时',
        }[code]
        const local = code === 'MINERU_LOCAL' && /^本地 MinerU [^\r\n]{1,70}$/.test(msg.error.message) && msg.error.message
        task.reject(new Error(reason || local || '知识库操作失败'))
      } else task.resolve(msg.result)
    }
  }

  request(method, params, signal, timeout = 900000, progress) {
    signal?.throwIfAborted()
    if (this.closed) throw new Error('知识库进程已关闭')
    if (this.pending.size >= 16 || this.child.stdin.writableNeedDrain) throw new Error('知识库繁忙')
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
        if (progress && ['kb_reindex', 'kb_import', 'kb_update'].includes(method)) {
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
