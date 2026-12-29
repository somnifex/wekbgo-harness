// 队列一次只保留一个文件的字节；预检与传输共享固定的知识库会话。
function createImportQueue({ request, signal, change }) {
  let rows = [], batch, attempt, warning, phase = 'idle', running, controller, channels = [], notices = [], root = ''
  let last = 0, recognition
  const emit = () => {
    if (phase === 'uploading' && Date.now() - last < 100) return
    last = phase === 'uploading' ? Date.now() : 0
    change({ phase, warning, recognition, rows: rows.map(({ file, ...row }) => ({ ...row, canUpload: !!file })), channels, notices, root })
  }
  async function prepare(files, skipped = []) {
    if (running || ['preparing', 'parsing'].includes(phase)) throw new Error('请等待当前导入完成')
    if (files.length + skipped.length > 10000) throw new Error('每批最多选择 10000 个文件')
    phase = 'preparing'; rows = []; emit()
    try {
      warning = ''
      batch = undefined
      const result = files.length ? await request('importPlan', { files: files.map(file => ({ path: file.webkitRelativePath || file.name, size: file.size })) }, signal) : { entries: [], channels: [] }
      signal.throwIfAborted()
      batch = result.id; channels = result.channels; notices = result.notices || []; root = result.root
      rows = result.entries.map((row, index) => ({ ...row, index, file: files[index], loaded: 0 }))
      rows.push(...skipped.map(row => ({ ...row, state: 'skipped' })))
      phase = 'ready'; emit()
    } catch (error) { phase = 'idle'; emit(); throw error }
  }
  async function transfer(row, currentSignal) {
    let id
    try {
      row.state = 'uploading'; row.reason = ''; row.loaded = 0; emit()
      const bytes = new Uint8Array(await row.file.arrayBuffer())
      currentSignal.throwIfAborted()
      const revision = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)), n => n.toString(16).padStart(2, '0')).join('')
      const started = await request('upload', { mode: 'start', name: row.path, size: row.size, batch, index: row.index }, currentSignal)
      if (started.saved) { row.saved = started.saved; row.loaded = row.size; return }
      if (started.exists) { row.state = 'existing'; row.reason = '目标文件已存在，未覆盖'; return }
      id = started.id
      for (let offset = 0; offset < bytes.length; offset += 192 * 1024) {
        currentSignal.throwIfAborted()
        const chunk = bytes.subarray(offset, offset + 192 * 1024)
        let text = ''
        for (let i = 0; i < chunk.length; i += 8192) text += String.fromCharCode(...chunk.subarray(i, i + 8192))
        await request('upload', { mode: 'append', id, offset, data: btoa(text) }, currentSignal)
        row.loaded = Math.min(bytes.length, offset + chunk.length); emit()
      }
      row.saved = await request('upload', { mode: 'finish', id, revision }, currentSignal)
      id = undefined
      if (row.saved.exists) { row.saved = undefined; row.state = 'existing'; row.reason = '目标文件已存在，未覆盖' }
    } finally {
      if (id) await request('upload', { mode: 'cancel', id }, AbortSignal.timeout(5000)).catch(() => {})
    }
  }
  function sync(result) {
    if (!result?.id || !Array.isArray(result.entries) || batch && result.id !== batch) throw new Error('导入状态不可用')
    recognition = result.recognition
    batch = result.id; attempt = result.attempt; root = result.root
    const skipped = rows.filter(row => row.index === undefined)
    rows = result.entries.map((entry, index) => {
      const file = !entry.saved && rows[index]?.file
      return { ...entry, file, loaded: entry.saved ? entry.size : 0 }
    }).concat(skipped)
    phase = result.approved ? 'pending' : result.running ? 'parsing' : 'done'
    warning = result.warning; emit()
  }
  async function refresh() {
    const previous = batch, before = phase
    if (!['idle','parsing','pending','done'].includes(phase)) return
    const result = await request('importState', {}, signal)
    if (signal.aborted || previous !== batch || phase !== before) return
    if (result?.id && (result.approved || result.running || result.entries.some(row => row.state !== 'waiting' || row.saved))) sync(result)
    else if (batch && phase === 'done') { batch = undefined; rows = []; phase = 'idle'; emit() }
    else if (batch) throw new Error('导入状态不可用')
  }
  async function execute(retry, index) {
    controller = new AbortController()
    const currentSignal = AbortSignal.any([signal, controller.signal])
    const items = rows.filter(row => (index === undefined || row.index === index) && row.error?.retryable !== false && (row.state === 'waiting' ||
      retry && (row.saved || row.file) && ['retained','failed','cancelled','review','interrupted'].includes(row.state)))
    if (!items.length) return
    attempt = crypto.randomUUID()
    const args = { batch, attempt, indexes: items.map(row => row.index) }
    const submit = async (op, data) => {
      try { return await request(op, data, currentSignal) }
      catch (error) {
        currentSignal.throwIfAborted()
        if (error.name !== 'TypeError' && !/回执|断开|网络/.test(error.message)) throw error
        return request(op, data, currentSignal)
      }
    }
    phase = 'uploading'; warning = ''; emit()
    try {
      const approval = await submit('importApprove', args)
      if (approval?.channels) {
        if (!window.confirm(approval.channels.join('\n'))) { phase = 'done'; emit(); return }
        await submit('importApprove', { ...args, confirmed: true })
      }
      for (const row of items) {
        currentSignal.throwIfAborted()
        try {
          if (!row.saved) await transfer(row, currentSignal)
          if (row.state === 'existing') continue
          row.state = 'queued'; row.reason = ''
        } catch (error) {
          row.state = currentSignal.aborted ? 'cancelled' : 'failed'
          row.reason = currentSignal.aborted ? '上传已取消' : error.message || '上传失败'
        } finally { emit() }
      }
      currentSignal.throwIfAborted()
      sync(await submit('importStart', { batch, attempt: args.attempt }))
    } catch (error) {
      if (!currentSignal.aborted) {
        const state = await request('importState', {}, currentSignal).catch(() => null)
        if (state?.id === batch && state.attempt === args.attempt && state.started) return sync(state)
        if (state?.attempt === args.attempt && state.approved) await request('importCancel', { batch, attempt, uploadOnly: true }, currentSignal).catch(() => {})
      }
      for (const row of items) if (row.state !== 'existing') {
        row.state = currentSignal.aborted ? 'cancelled' : 'failed'
        row.reason = currentSignal.aborted ? '' : error.message || '导入失败'
      }
      phase = 'done'; emit()
    }
  }
  function start(retry = false, index) {
    if (!batch || running || ['pending','parsing'].includes(phase)) return running
    running = execute(retry, index).finally(() => { running = undefined })
    return running
  }
  return { prepare, refresh, start, retry: index => start(true, index), attach(data) { rows = []; batch = undefined; sync(data) },
    async decide(choice) {
      if (!recognition) return
      await request('recognitionDecision', { batch, token: recognition.token, choice }, signal)
      await refresh()
    },
    async finishUpload() {
      if (phase !== 'pending' || !window.confirm('结束此批次的上传？其他窗口尚未上传完的文件需要重新选择。')) return
      await request('importCancel', { batch, attempt, uploadOnly: true, leave: true }, signal)
      await refresh()
    },
    async cancel(uploadOnly = false) {
      if (uploadOnly && phase !== 'uploading') return
      if (batch) await request('importCancel', { batch, attempt, uploadOnly, leave: uploadOnly }, AbortSignal.timeout(5000)).catch(() => {})
      controller?.abort()
      if (['pending','parsing'].includes(phase) && !signal.aborted) await refresh().catch(() => {})
    },
    dismiss() {
      if (running || ['preparing','parsing'].includes(phase)) return
      if (batch) request('importDismiss', { batch }, AbortSignal.timeout(5000)).catch(() => {})
      batch = undefined; rows = []; phase = 'idle'; emit()
    },
  }
}

async function collectImportFiles(event) {
  const data = event.dataTransfer
  const items = Array.from(data?.items || []).filter(item => item.kind !== 'string').map(item => ({ entry: item.webkitGetAsEntry?.(), file: item.getAsFile?.() }))
  if (!items.some(item => item.entry)) {
    const files = Array.from(data?.files || [])
    if (files.length > 10000) throw new Error('每批最多选择 10000 个文件')
    return { files, skipped: [] }
  }
  const files = [], skipped = []
  async function visit(entry, parent = '') {
    const path = parent + entry.name
    if (files.length + skipped.length >= 10000) throw new Error('每批最多选择 10000 个文件')
    try {
      if (entry.isFile) {
        let file = await new Promise((resolve, reject) => entry.file(resolve, reject))
        if (parent) {
          file = new File([file], file.name, { type: file.type, lastModified: file.lastModified })
          Object.defineProperty(file, 'webkitRelativePath', { value: path })
        }
        files.push(file)
      } else if (entry.isDirectory) {
        const reader = entry.createReader()
        for (;;) {
          const children = await new Promise((resolve, reject) => reader.readEntries(resolve, reject))
          if (!children.length) break
          for (const child of children) await visit(child, path + '/')
        }
      }
    } catch (error) {
      if (error.message === '每批最多选择 10000 个文件') throw error
      skipped.push({ path, size: 0, reason: '无法读取文件或目录，请检查访问权限' })
    }
  }
  for (const { entry, file } of items) {
    if (entry) await visit(entry)
    else if (file) {
      if (files.length + skipped.length >= 10000) throw new Error('每批最多选择 10000 个文件')
      files.push(file)
    }
  }
  return { files, skipped }
}
