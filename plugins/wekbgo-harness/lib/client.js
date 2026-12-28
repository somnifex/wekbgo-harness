// 队列一次只保留一个文件的字节；预检与传输共享固定的知识库会话。
function createImportQueue({ request, signal, change }) {
  let rows = [], batch, warning, phase = 'idle', running, controller, channels = [], notices = [], root = ''
  const emit = () => change({ phase, warning, rows: rows.map(({ file, ...row }) => ({ ...row, canUpload: !!file })), channels, notices, root })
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
    batch = result.id; root = result.root
    const skipped = rows.filter(row => row.index === undefined)
    rows = result.entries.map((entry, index) => {
      const file = !entry.saved && rows[index]?.file
      return { ...entry, file, loaded: entry.saved ? entry.size : 0 }
    }).concat(skipped)
    phase = result.running ? 'parsing' : 'done'
    warning = result.warning; emit()
  }
  async function refresh() {
    const previous = batch, before = phase
    if (!['idle','parsing'].includes(phase)) return
    const result = await request('importState', {}, signal)
    if (signal.aborted || previous !== batch || phase !== before) return
    if (result?.id && (result.running || result.entries.some(row => row.state !== 'waiting' || row.saved))) sync(result)
    else if (batch) throw new Error('导入状态不可用')
  }
  async function execute(retry, index) {
    controller = new AbortController()
    const currentSignal = AbortSignal.any([signal, controller.signal])
    const items = rows.filter(row => (index === undefined || row.index === index) && (row.state === 'waiting' ||
      retry && (row.saved || row.file) && ['failed','cancelled','review','interrupted'].includes(row.state)))
    if (!items.length) return
    const args = { batch, indexes: items.map(row => row.index) }
    phase = 'uploading'; warning = ''; emit()
    try {
      const approval = await request('importApprove', args, currentSignal)
      if (approval?.channels) {
        if (!window.confirm(approval.channels.join('\n'))) { phase = 'done'; emit(); return }
        await request('importApprove', { ...args, confirmed: true }, currentSignal)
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
      sync(await request('importStart', { batch }, currentSignal))
    } catch (error) {
      for (const row of items) if (row.state !== 'existing') {
        row.state = currentSignal.aborted ? 'cancelled' : 'failed'
        row.reason = currentSignal.aborted ? '' : error.message || '导入失败'
      }
      phase = 'done'; emit()
    }
  }
  function start(retry = false, index) {
    if (!batch || running || phase === 'parsing') return running
    running = execute(retry, index).finally(() => { running = undefined })
    return running
  }
  return { prepare, refresh, start, retry: index => start(true, index),
    async cancel(uploadOnly = false) {
      if (uploadOnly && phase !== 'uploading') return
      if (batch) await request('importCancel', { batch, uploadOnly }, AbortSignal.timeout(5000)).catch(() => {})
      controller?.abort()
      if (phase === 'parsing' && !signal.aborted) await refresh().catch(() => {})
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

// DSH 的 Web 客户端按模块名加载插件，并共享宿主的 React 实例。
window.__ModuleLoader__.load({
  id: 'wekbgo-harness',
  factory(require) {
    const { createElement: h, useState, useEffect, useRef, useSyncExternalStore } = require('react')
    // Lucide 图标数据随插件离线分发，许可见 lib/LUCIDE-LICENSE.txt。
    const icons = {
      Library: [["path",{"d":"m16 6 4 14"}],["path",{"d":"M12 6v14"}],["path",{"d":"M8 8v12"}],["path",{"d":"M4 4v16"}]],
      Folder: [["path",{"d":"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"}]],
      FolderPlus: [["path",{"d":"M12 10v6"}],["path",{"d":"M9 13h6"}],["path",{"d":"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"}]],
      Star: [["path",{"d":"M11.525 2.295a.53.53 0 0 1 .95 0l2.31 4.679a2.123 2.123 0 0 0 1.595 1.16l5.166.756a.53.53 0 0 1 .294.904l-3.736 3.638a2.123 2.123 0 0 0-.611 1.878l.882 5.14a.53.53 0 0 1-.771.56l-4.618-2.428a2.122 2.122 0 0 0-1.973 0L6.396 21.01a.53.53 0 0 1-.77-.56l.881-5.139a2.122 2.122 0 0 0-.611-1.879L2.16 9.795a.53.53 0 0 1 .294-.906l5.165-.755a2.122 2.122 0 0 0 1.597-1.16z"}]],
      Pin: [["path",{"d":"M12 17v5"}],["path",{"d":"M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"}]],
      Trash2: [['path',{d:'M3 6h18'}],['path',{d:'M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6'}],['path',{d:'M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2'}],['path',{d:'M10 11v6'}],['path',{d:'M14 11v6'}]],
      Ellipsis: [["circle",{"cx":"12","cy":"12","r":"1"}],["circle",{"cx":"19","cy":"12","r":"1"}],["circle",{"cx":"5","cy":"12","r":"1"}]],
      Search: [["path",{"d":"m21 21-4.34-4.34"}],["circle",{"cx":"11","cy":"11","r":"8"}]],
      SlidersHorizontal: [["path",{"d":"M10 5H3"}],["path",{"d":"M12 19H3"}],["path",{"d":"M14 3v4"}],["path",{"d":"M16 17v4"}],["path",{"d":"M21 12h-9"}],["path",{"d":"M21 19h-5"}],["path",{"d":"M21 5h-7"}],["path",{"d":"M8 10v4"}],["path",{"d":"M8 12H3"}]],
      Settings: [["path",{"d":"M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915"}],["circle",{"cx":"12","cy":"12","r":"3"}]],
      FileText: [["path",{"d":"M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z"}],["path",{"d":"M14 2v5a1 1 0 0 0 1 1h5"}],["path",{"d":"M10 9H8"}],["path",{"d":"M16 13H8"}],["path",{"d":"M16 17H8"}]],
      ChevronRight: [["path",{"d":"m9 18 6-6-6-6"}]],
      ChevronDown: [["path",{"d":"m6 9 6 6 6-6"}]],
      List: [["path",{"d":"M3 5h.01"}],["path",{"d":"M3 12h.01"}],["path",{"d":"M3 19h.01"}],["path",{"d":"M8 5h13"}],["path",{"d":"M8 12h13"}],["path",{"d":"M8 19h13"}]],
      LayoutGrid: [["rect",{"width":"7","height":"7","x":"3","y":"3","rx":"1"}],["rect",{"width":"7","height":"7","x":"14","y":"3","rx":"1"}],["rect",{"width":"7","height":"7","x":"14","y":"14","rx":"1"}],["rect",{"width":"7","height":"7","x":"3","y":"14","rx":"1"}]],
      ArrowLeft: [["path",{"d":"m12 19-7-7 7-7"}],["path",{"d":"M19 12H5"}]],
      Upload: [["path",{"d":"M12 3v12"}],["path",{"d":"m17 8-5-5-5 5"}],["path",{"d":"M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"}]],
      RefreshCw: [["path",{"d":"M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"}],["path",{"d":"M21 3v5h-5"}],["path",{"d":"M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"}],["path",{"d":"M8 16H3v5"}]],
      X: [["path",{"d":"M18 6 6 18"}],["path",{"d":"m6 6 12 12"}]],
      Pencil: [["path",{"d":"M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z"}],["path",{"d":"m15 5 4 4"}]],
      FolderMinus: [["path",{"d":"M9 13h6"}],["path",{"d":"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"}]],
      ArrowDownWideNarrow: [["path",{"d":"m3 16 4 4 4-4"}],["path",{"d":"M7 20V4"}],["path",{"d":"M11 4h10"}],["path",{"d":"M11 8h7"}],["path",{"d":"M11 12h4"}]],
      Check: [["path",{"d":"M20 6 9 17l-5-5"}]],
      Inbox: [["polyline",{"points":"22 12 16 12 14 15 10 15 8 12 2 12"}],["path",{"d":"M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"}]],
      History: [["path",{"d":"M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"}],["path",{"d":"M3 3v5h5"}],["path",{"d":"M12 7v5l4 2"}]],
      BookOpen: [["path",{"d":"M12 7v14"}],["path",{"d":"M3 18a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h5a4 4 0 0 1 4 4 4 4 0 0 1 4-4h5a1 1 0 0 1 1 1v13a1 1 0 0 1-1 1h-6a3 3 0 0 0-3 3 3 3 0 0 0-3-3z"}]],
      Database: [["ellipse",{"cx":"12","cy":"5","rx":"9","ry":"3"}],["path",{"d":"M3 5V19A9 3 0 0 0 21 19V5"}],["path",{"d":"M3 12A9 3 0 0 0 21 12"}]],
      ScanText: [["path",{"d":"M3 7V5a2 2 0 0 1 2-2h2"}],["path",{"d":"M17 3h2a2 2 0 0 1 2 2v2"}],["path",{"d":"M21 17v2a2 2 0 0 1-2 2h-2"}],["path",{"d":"M7 21H5a2 2 0 0 1-2-2v-2"}],["path",{"d":"M7 8h8"}],["path",{"d":"M7 12h10"}],["path",{"d":"M7 16h6"}]],
      ListChecks: [["path",{"d":"M13 5h8"}],["path",{"d":"M13 12h8"}],["path",{"d":"M13 19h8"}],["path",{"d":"m3 17 2 2 4-4"}],["path",{"d":"m3 7 2 2 4-4"}]],
      Layers: [["path",{"d":"M12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83z"}],["path",{"d":"M2 12a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 12"}],["path",{"d":"M2 17a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 17"}]],
    }
    function icon(name, size = 16, filled = false) {
      return h('svg', { width: size, height: size, viewBox: '0 0 24 24', 'aria-hidden': true,
        stroke: 'currentColor', strokeWidth: 1.8, strokeLinecap: 'round', strokeLinejoin: 'round', fill: filled ? 'currentColor' : 'none' },
        icons[name].map(([tag, attrs], key) => h(tag, { ...attrs, key })))
    }
    const button = (label, onClick, disabled = false) => h('button', { type: 'button', onClick, disabled }, label)
    const panelId = 'wekbgo-harness'
    const rootExample = 'D:\\WeKnowledge\\项目资料 或 ~/WeKnowledge'
    class ManagementError extends Error {}
    const tool = (name, label, onClick, disabled, pressed) => h('button', { type: 'button', className: 'wk-icon',
      'aria-label': label, title: label, onClick, disabled, 'aria-pressed': pressed }, icon(name, 16, pressed && name === 'Star'))
    const setting = (key, value) => ({ op: 'set', path: [key], value })
    const directoryName = root => root.split(/[\\/]/).filter(Boolean).pop() || root
    function catalog({ root, libraries = [], librariesInitialized }) {
      if (librariesInitialized || !root) return libraries
      return libraries.some(item => item.root === root) ? libraries : [{ root, name: directoryName(root) }, ...libraries]
    }
    async function checkedRoot(root, others, signal) {
      const result = await settingsRequest('checkRoot', { root, others: others.map(item => item.root) }, signal)
      if (!result.root) throw new Error('目录不可用')
      signal?.throwIfAborted()
      if (result.token) {
        const checked = await settingsRequest('checkRoot', {}, signal, result.token)
        if (checked.root !== result.root) throw new Error('请重新确认知识库目录')
      }
      return result.root
    }
    function Modal({ title, close, children, busy, className }) {
      const ref = useRef()
      useEffect(() => {
        const el = ref.current
        el.showModal()
        return () => el.close()
      }, [])
      return h('dialog', { ref, className, 'aria-label': title, onCancel: e => { e.preventDefault(); if (!busy) close() } },
        h('header', { className: 'wk-bar' }, h('h2', null, title), tool('X', '关闭', close, busy)), children)
    }
    async function saveLibraries(form, rows, target) {
      const { value, revision } = form.state
      const libraries = catalog(value)
      const ops = []
      if (target) {
        target.root = await checkedRoot(target.root, libraries)
        if (!libraries.length) ops.push(setting('root', target.root))
      }
      ops.push(setting('libraries', rows), setting('librariesInitialized', true))
      if (!await form.mutate(ops, revision)) throw new Error('设置已更新，未保存，请重新打开')
    }
    function LibraryEditor({ ctx, row, close, busy, save, error }) {
      const [root, setRoot] = useState(row?.root || '')
      const [name, setName] = useState(row?.name || '')
      const [description, describe] = useState(row?.description || '')
      const [warning, warn] = useState('')
      const picker = globalThis.__DSH_DIRECTORY_PICKER__ || ctx.get?.('uiWorkspace')
      async function pick() {
        try {
          const path = await (picker.pick ? picker.pick() : picker.pickDirectory())
          if (path) { setRoot(path); if (!name) setName(directoryName(path)) }
        } catch { warn('无法打开目录') }
      }
      function submit(event) {
        event.preventDefault()
        if (busy) return
        if (!name.trim() || !root.trim()) return warn('请填写名称和目录')
        warn('')
        save({ ...row, root: row?.root || root.trim(), name: name.trim(), description: description.trim() })
      }
      return h(Modal, { title: row ? '编辑知识库' : '新建知识库', close, busy },
        h('div', { className: 'wk-editor', onKeyDown: e => {
          if (e.key === 'Enter' && !e.nativeEvent.isComposing && e.target.tagName === 'INPUT') submit(e)
        } },
          h('label', null, '知识库名称', h('input', { value: name, maxLength: 80, required: true, disabled: busy, onChange: e => setName(e.target.value) })),
          h('label', null, '知识库目录', h('input', { value: root, required: true, disabled: busy || !!row,
            placeholder: rootExample, onChange: e => setRoot(e.target.value) })),
          !row && picker && button('选择目录', pick, busy),
          h('label', null, '描述', h('textarea', { rows: 3, maxLength: 500, value: description, disabled: busy, onChange: e => describe(e.target.value) })),
          (warning || error) && h('output', { role: 'alert' }, warning || error), h('footer', null, button('取消', close, busy),
            h('button', { className: 'wk-primary', type: 'button', disabled: busy, onClick: submit }, row ? '保存' : '创建并打开'))))
    }
    function ChatLibraries({ sessionId, store }) {
      const [data, update] = useState({ ids: [], libraries: [] })
      const [draft, edit] = useState(null)
      const [busy, lock] = useState(false)
      const [error, warn] = useState('')
      const [query, search] = useState('')
      const version = useRef(0)
      const base = useRef([])
      const channel = useRef(null)
      const saving = useRef(false)
      async function sync(ids) {
        if (saving.current) return
        const token = ++version.current
        if (ids) { saving.current = true; lock(true) }
        try {
          const result = await settingsRequest('selection', { sessionId, ids, expected: ids && base.current })
          if (token !== version.current) return
          update(result)
          if (result.conflict || !ids && draft && JSON.stringify(base.current) !== JSON.stringify(result.ids)) {
            base.current = result.ids
            edit(result.ids); warn('选择已更新，请重新确认')
            return
          }
          warn('')
          edit(prev => prev?.filter(id => result.libraries.some(row => row.id === id)) ?? null)
          if (ids) { edit(null); channel.current?.postMessage(sessionId) }
        } catch (err) { if (token === version.current) warn(err.message.startsWith('请') ? err.message : '未能同步知识库选择') }
        finally { if (ids) { saving.current = false; lock(false) } }
      }
      useEffect(() => {
        const load = () => sync()
        load()
        const off = store.subscribe(load)
        const bus = channel.current = window.BroadcastChannel && new BroadcastChannel('wekbgo-harness:selection')
        if (bus) bus.onmessage = e => { if (e.data === sessionId) load() }
        window.addEventListener('focus', load)
        return () => { off(); bus?.close(); channel.current = null; window.removeEventListener('focus', load) }
      }, [store, sessionId, !!draft])
      const chosen = data.libraries.filter(row => data.ids.includes(row.id))
      const matches = data.libraries.filter(row => row.name.toLowerCase().includes(query.trim().toLowerCase()))
      const title = chosen.length ? chosen.map(row => row.name).join('、') : '未选择知识库'
      const close = () => { edit(null); search('') }
      return h('div', { className: 'wk-app wk-chat' }, h('style', null, css),
        h('button', { type: 'button', className: 'wk-trigger', 'aria-label': '选择知识库 · ' + title, 'aria-haspopup': 'dialog',
          title: error || title, disabled: busy || !error && !data.libraries.length, 'aria-pressed': !!chosen.length,
          onClick: () => { search(''); base.current = data.ids; edit(data.ids) } },
          icon('Library'), h('span', null, chosen.length === 1 ? title : '知识库'), chosen.length > 1 && chosen.length),
        draft && h(Modal, { title: '选择知识库', close, busy },
          h('div', { className: 'wk-list' },
            h('input', { type: 'search', value: query, 'aria-label': '搜索知识库', placeholder: '搜索知识库', onChange: e => search(e.target.value) }),
            !matches.length && !error && h('p', { role: 'status' }, '未找到匹配的知识库'),
            matches.map(row =>
              h('label', { key: row.id }, h('input', { type: 'checkbox', disabled: busy, checked: draft.includes(row.id),
                onChange: e => edit(e.target.checked ? [...draft, row.id] : draft.filter(id => id !== row.id)) }),
                h('span', null, row.name, h('small', { title: row.root }, row.root)))),
            error && h('output', { role: 'alert' }, error),
            h('footer', null, h('span', null, '已选 ' + draft.length + ' 个'), button('清空', () => edit([]), busy || !draft.length),
              h('button', { type: 'button', className: 'wk-primary', disabled: busy || !data.libraries.length, onClick: () => sync(draft) }, '确定')))))
    }
    function LibraryActions({ row, disabled, revision, edit, pin }) {
      const [menu, show] = useState(false)
      const [action, choose] = useState('')
      const base = useRef()
      function confirmRemoval(label) { base.current = revision; choose(label) }
      const [name, type] = useState('')
      const [error, warn] = useState('')
      const [busy, lock] = useState(false)
      const anchor = useRef()
      const permanent = action === '永久删除'
      function close() { choose(''); type(''); warn('') }
      useEffect(() => {
        if (!menu) return
        const outside = event => { if (!anchor.current?.contains(event.target) || event.key === 'Escape') show(false) }
        document.addEventListener('pointerdown', outside)
        document.addEventListener('keydown', outside)
        return () => { document.removeEventListener('pointerdown', outside); document.removeEventListener('keydown', outside) }
      }, [menu])
      async function remove() {
        lock(true); warn('')
        try {
          const { root } = row
          const { instance } = await settingsRequest('librarySession', {}, undefined, undefined, root)
          await settingsRequest(permanent ? 'deleteLibrary' : 'removeLibrary', { root, revision: base.current, confirmName: name }, undefined, undefined, root, instance)
          close()
        } catch (err) { warn(err.message) } finally { lock(false) }
      }
      function item(iconName, label, run, danger) {
        return h('button', { type: 'button', className: danger ? 'wk-danger' : '', 'aria-label': label + ' ' + row.name,
          onClick: () => { show(false); run() } }, icon(iconName), label)
      }
      return h('div', { className: 'wk-more', ref: anchor },
        h('button', { type: 'button', className: 'wk-icon', disabled, 'aria-label': '更多操作 ' + row.name,
          'aria-expanded': menu, onClick: () => show(!menu) }, icon('Ellipsis')),
        menu && h('div', { className: 'wk-menu' },
          pin && item('Pin', row.pinned ? '取消置顶' : '置顶', pin),
          edit && item('Pencil', '编辑', edit),
          item('FolderMinus', '移除登记', () => confirmRemoval('移除登记')),
          item('Trash2', '永久删除', () => confirmRemoval('永久删除'), true)),
        action && h(Modal, { title: action, close, busy }, h('div', { className: 'wk-editor' },
          h('strong', null, icon('Folder'), row.name), h('span', { className: 'wk-muted' }, row.root),
          h('span', { className: permanent ? 'wk-danger' : '' }, permanent ? '将永久删除目录及全部内容，无法撤销。' : '保留磁盘文件，取消对话中的选择。'),
          permanent && h('label', null, '输入知识库名称确认', h('input', { value: name, autoComplete: 'off', disabled: busy,
            onKeyDown: e => { if (e.key === 'Enter') e.preventDefault() }, onChange: e => type(e.target.value) })),
          error && h('output', { role: 'alert' }, error),
          h('footer', null, button('取消', close, busy), h('button', { type: 'button', className: permanent ? 'wk-destructive' : 'wk-primary',
            disabled: disabled || busy || permanent && name.trim() !== row.name, onClick: remove }, action)))))
    }
    // 上传与文档视图分离，切库只卸载浏览器中的文档列表。
    function useImports() {
      const entries = useRef(new Map())
      const [, redraw] = useState(0)
      useEffect(() => {
        const leave = () => { for (const item of entries.current.values()) item.queue.cancel(true) }
        window.addEventListener?.('pagehide', leave)
        return () => {
          window.removeEventListener?.('pagehide', leave)
          leave()
          for (const item of entries.current.values()) item.controller.abort()
          entries.current.clear()
        }
      }, [])
      function connect(root, name, instance, request) {
        const current = entries.current.get(root)
        if (current?.instance === instance) return current.queue
        current?.controller.abort()
        const controller = new AbortController()
        const item = { root, name, instance, controller, state: { phase: 'idle' } }
        entries.current.set(root, item)
        const update = () => { if (!controller.signal.aborted) redraw(n => n + 1) }
        const queue = item.queue = createImportQueue({
          signal: controller.signal, request: (op, args, signal) => request(op, args, undefined, signal),
          change: state => { item.state = state; update() },
        })
        queue.refresh().catch(() => {})
        return queue
      }
      function panels(rows) {
        const live = Array.from(entries.current.values()).filter(item => rows.some(row => row.root === item.root) && item.state.phase !== 'idle')
        return live.length > 0 && h('aside', { className: 'wk-dock' }, live.map(item => h(ImportPanel, { key: item.instance, item })))
      }
      return { connect, panels, phase: root => entries.current.get(root)?.state.phase }
    }
    const importLabels = { waiting: '等待导入', uploading: '上传中', queued: '等待解析', running: '解析中', done: '已完成',
      review: '待复核', existing: '已存在', skipped: '已跳过', failed: '失败', interrupted: '已中断', cancelled: '已取消' }
    function ImportPanel({ item }) {
      const { queue, state, name } = item
      const { phase, rows } = state
      const [page, turn] = useState(0)
      const [filter, choose] = useState('全部')
      const [folded, fold] = useState(false)
      const [error, warn] = useState('')
      useEffect(() => {
        if (phase !== 'parsing') return
        let timer, stopped = false
        async function refresh() {
          try { await queue.refresh(); warn('') }
          catch (err) { warn(err.message) }
          if (!stopped) timer = setTimeout(refresh, 1200)
        }
        refresh()
        return () => { stopped = true; clearTimeout(timer) }
      }, [phase, queue])
      useEffect(() => { if (phase === 'ready' || phase === 'uploading') { choose('全部'); turn(0); fold(false) } }, [phase])
      if (phase === 'preparing') return h('div', { className: 'wk-import', role: 'status' }, '正在检查文件')
      const ready = phase === 'ready', done = phase === 'done', uploading = phase === 'uploading'
      const counts = Object.fromEntries(Object.keys(importLabels).map(key => [key, 0]))
      for (const row of rows) counts[row.state]++
      const summary = '共 ' + rows.length + ' 项 · ' + Object.entries(importLabels).filter(([key]) => counts[key]).map(([key, label]) => label + ' ' + counts[key]).join(' · ')
      const retryable = row => (row.saved || row.canUpload) && (['failed','interrupted','cancelled','review'].includes(row.state) || row.saved && row.state === 'waiting')
      const active = row => !done && ['waiting','queued','running','uploading'].includes(row.state)
      const groups = { 全部: rows, [ready ? '待导入' : '进行中']: rows.filter(active),
        [ready ? '已跳过' : '需处理']: rows.filter(row => !active(row) && row.state !== 'done') }
      const list = groups[filter] || rows
      const pages = Math.ceil(list.length / 50), current = Math.max(0, Math.min(page, pages - 1))
      const size = n => n >= 1048576 ? (n / 1048576).toFixed(1) + ' MB' : n >= 1024 ? Math.ceil(n / 1024) + ' KB' : n + ' B'
      const bytes = rows.filter(row => row.state === 'waiting').reduce((sum, row) => sum + row.size, 0)
      const header = h('div', { className: 'wk-bar wk-import-head' },
        h('div', { className: 'wk-crumb' }, icon(ready ? 'Folder' : 'Upload', 18), h('strong', null, name)),
        ready && h('small', null, size(bytes)))
      const content = [
        h('div', { key: 'filters', className: 'wk-segments' }, Object.entries(groups).map(([label, items]) => h('button', {
          type: 'button', key: label, 'aria-pressed': label === filter, onClick: () => { choose(label); turn(0) } }, label, h('small', null, items.length)))),
        h('ul', { key: 'list', className: 'wk-import-list' }, list.slice(current * 50, current * 50 + 50).map((row, i) => h('li', { key: row.index ?? row.path + i },
          icon('FileText', 17), h('div', null, h('span', { title: row.path }, row.path),
            h('small', null, [size(row.size), row.reason, row.total && row.done + ' / ' + row.total].filter(Boolean).join(' · '))),
          h('span', { className: 'wk-status ' + row.state }, row.state === 'uploading' ? Math.round(row.loaded / row.size * 100) + '%' : row.stage || (row.saved && row.state === 'waiting' ? '已上传' : importLabels[row.state])),
          done && retryable(row) && tool('RefreshCw', '重试 ' + row.path, () => queue.retry(row.index))))),
        pages > 1 && h('div', { key: 'pages', className: 'wk-bar wk-pages' }, button('上一页', () => turn(current - 1), current === 0),
          h('small', null, (current + 1) + ' / ' + pages), button('下一页', () => turn(current + 1), current + 1 >= pages)),
      ]
      if (ready) return h(Modal, { title: '确认导入', className: 'wk-import wk-preview', close: queue.dismiss }, header,
        h('div', { className: 'wk-muted', role: 'status' }, summary), content,
        state.channels.map(channel => h('div', { key: channel, className: 'wk-recipient' }, channel)),
        state.notices.map(notice => h('small', { key: notice }, notice)),
        h('footer', null, button('取消', queue.dismiss), h('button', { type: 'button', className: 'wk-primary', disabled: !counts.waiting, onClick: () => queue.start() }, '确认导入')))
      const complete = rows.length - groups['进行中'].length
      const uploaded = rows.length - counts.waiting - counts.uploading
      return h('section', { className: 'wk-import wk-progress', 'aria-label': '批量导入' },
        h('div', { className: 'wk-bar' }, h('h3', null, icon('Upload', 18), done ? '导入结果' : uploading ? '正在上传' : '后台解析'),
          h('div', { className: 'wk-tools' }, h('small', null, name), tool(folded ? 'ChevronRight' : 'ChevronDown', folded ? '展开进度' : '折叠进度', () => fold(!folded)))),
        h('progress', { 'aria-label': '导入进度', value: uploading ? uploaded : complete, max: rows.length }),
        h('div', { role: 'status', 'aria-atomic': true, className: 'wk-muted' }, summary),
        (error || state.warning) && h('output', { role: 'alert' }, error || state.warning),
        !folded && content,
        !folded && h('footer', null, done && rows.some(retryable) && button('重试未成功项', () => queue.start(true)),
          done ? button('关闭结果', queue.dismiss) : button('取消剩余导入', () => queue.cancel())))
    }
    function Workspace({ ctx, store }) {
      const imports = useImports()
      const state = useSyncExternalStore(useRef(fn => store.subscribe(fn)).current, () => store.getSnapshot())
      const [opened, open] = useState(null)
      const [edit, setEdit] = useState(null)
      const [scope, filter] = useState('全部')
      const [query, search] = useState('')
      const [order, sort] = useState('最近访问')
      const [busy, lock] = useState(false)
      const [error, warn] = useState('')
      const [settings, configure] = useState(false)
      const [dirty, setDirty] = useState(false)
      const [saving, setSaving] = useState(false)
      const [folded, fold] = useState({})
      if (state.status !== 'ready') return h('p', { role: 'status' }, state.status === 'loading' ? '正在载入知识库' : '设置未就绪')
      const { value, revision, writable } = state
      if (value.configVersion !== 1) return h('p', { role: 'alert' }, '配置版本不兼容')
      const libraries = catalog(value)
      const current = libraries.find(item => item.root === (opened || value.root))
      const disabled = busy || !writable
      const form = { state, mutate: (ops, base) => store.mutate(ops, base) }
      const close = () => { setEdit(null); warn('') }
      async function commit(rows, target) {
        if (disabled) return
        lock(true); warn('')
        try {
          await saveLibraries(form, rows, target)
          close()
          if (target) { open(target.root); search(''); filter('全部') }
        } catch (err) { warn(err.message || '未能保存知识库') } finally { lock(false) }
      }
      function change(row, patch) {
        const next = { ...row, ...patch }
        return commit(libraries.map(item => item.root === row.root ? next : item))
      }
      function enter(row) {
        open(row.root)
        if (writable) change(row, { opened: Date.now() })
      }
      function save(item) {
        if (edit.base !== revision) return warn('设置已更新，未保存，请重新打开')
        if (edit.row) return change(edit.row, item)
        if (libraries.some(row => row.root === item.root)) return warn('该目录已登记为知识库')
        item.opened = Date.now()
        return commit([...libraries, item], item)
      }
      function editor(row) { warn(''); setEdit({ base: revision, row }) }
      function card(row) {
        return h('article', { key: row.root, className: 'wk-card' },
          h('button', { className: 'wk-link', type: 'button', disabled: busy, onClick: () => enter(row), 'aria-label': '打开 ' + row.name, title: row.root },
            h('strong', null, icon('Folder'), h('span', null, row.name)),
            h('span', { className: 'wk-summary' }, row.description || row.root),
            h('small', null, icon('Database', 14), '本地知识库', !!row.opened && h('time', null, new Date(row.opened).toLocaleDateString('zh-CN')))),
          h('div', { className: 'wk-tools' },
            tool('Star', '收藏 ' + row.name, () => change(row, { favorite: !row.favorite }), disabled, !!row.favorite),
            h(LibraryActions, { row, revision, disabled, edit: () => editor(row), pin: () => change(row, { pinned: !row.pinned }) })))
      }
      const groups = { 全部: libraries, 收藏: libraries.filter(item => item.favorite), 最近: libraries.filter(item => item.opened) }
      const keyword = query.trim().toLowerCase()
      const shown = groups[scope].filter(item => [item.root, item.name, item.description].join(' ').toLowerCase().includes(keyword))
        .sort((a,b) => order === '名称' ? a.name.localeCompare(b.name, 'zh-CN') : (b.opened || 0) - (a.opened || 0))
      function section(label, rows) {
        if (!rows.length) return null
        const collapsed = !!(!keyword && folded[label])
        return h('section', null, h('button', { type: 'button', className: 'wk-group', 'aria-expanded': !collapsed,
          onClick: () => fold({ ...folded, [label]: !collapsed }), disabled: !!keyword }, label, ' ', rows.length, icon(collapsed ? 'ChevronRight' : 'ChevronDown', 14)),
          !collapsed && h('div', { className: 'wk-grid' }, rows.map(card)))
      }
      const gear = tool('Settings', '知识库设置', () => configure(true), busy)
      return h('div', { className: 'wk-app wk-panel' }, h('style', null, css),
        h('div', { className: 'wk-content' },
          opened && current ? h('div', null,
            h('header', { className: 'wk-bar' }, h('div', { className: 'wk-crumb' },
              h('button', { type: 'button', onClick: () => open(null) }, icon('Library', 20), '知识库'), icon('ChevronRight'), h('h2', null, current.name)), gear),
            h('p', { className: 'wk-muted' }, current.root),
            h(Manager, { key: current.root, root: current.root, name: current.name, imports, full: true, compatible: value.parser === 'mineru' && value.mineruMode === 'compatible' })) :
          h('div', null,
            h('header', { className: 'wk-bar' }, h('h1', null, icon('Library', 24), '知识库'),
              h('div', { className: 'wk-tools' }, gear,
                h('select', { 'aria-label': '排序', value: order, onChange: e => sort(e.target.value) }, ['最近访问','名称'].map(v => h('option', { key: v, value: v }, '排序 · ' + v))),
                h('button', { className: 'wk-primary', type: 'button', disabled, onClick: () => editor(null) }, icon('FolderPlus'), '新建知识库'))),
            h('div', { className: 'wk-bar wk-filter' },
              h('div', { className: 'wk-segments' }, Object.entries(groups).map(([name, rows]) => h('button', { type: 'button', key: name,
                'aria-pressed': scope === name, onClick: () => filter(name) }, name, h('small', null, rows.length)))),
              h('label', { className: 'wk-search' }, icon('Search'), h('input', { type: 'search', placeholder: '搜索', 'aria-label': '搜索知识库', value: query, onChange: e => search(e.target.value) }))),
            !edit && error && h('output', { role: 'alert' }, error),
            section('置顶', shown.filter(item => item.pinned)), section('我的知识库', shown.filter(item => !item.pinned)),
            !shown.length && h('div', { className: 'wk-empty' }, icon('Search', 24), keyword ? '未找到匹配的知识库' : scope === '全部' ? '暂无知识库' : '暂无' + scope + '知识库',
              (keyword || scope !== '全部') && button('查看全部', () => { filter('全部'); search('') })),
            edit && h(LibraryEditor, { ctx, row: edit.row, close, busy, error, save })),
          !settings && imports.panels(libraries),
          settings && h(Modal, { title: '知识库设置', busy: saving, close: () => {
            if (!dirty || window.confirm('放弃尚未保存的设置？')) { configure(false); setDirty(false) }
          } }, h(Settings, { ctx, form, standalone: true, onDirty: setDirty, onSaving: setSaving, sharedImports: imports }))))
    }
    function Manager({ compatible, full, root, name, imports }) {
      const [tab, setTab] = useState('文档')
      const [grid, setGrid] = useState(false)
      const [folder, setFolder] = useState('')
      const [tag, setTag] = useState('')
      const [mode, setMode] = useState('hybrid')
      const [recent, setRecent] = useState(false)
      const [filters, setFilters] = useState(false)
      const [total, setTotal] = useState(0)
      const listing = useRef({})
      const [instance, setInstance] = useState('')
      const [connectionError, setConnectionError] = useState('')
      const [search, setSearch] = useState('')
      const [items, setItems] = useState([])
      const [selected, select] = useState(null)
      const [job, setJob] = useState({})
      const [message, report] = useState('')
      const [busy, lock] = useState(false)
      const [checked, mark] = useState([])
      const [issues, showIssues] = useState([])
      const [suggestions, propose] = useState([])
      const [picks, pick] = useState([])
      const [cursor, next] = useState(null)
      const [probe, setProbe] = useState('basic')
      const filePicker = require('react').useRef()
      const folderPicker = useRef()
      const importQueue = useRef()
      const phase = imports.phase(root)
      const importing = ['preparing', 'uploading', 'parsing'].includes(phase)
      const controller = require('react').useRef()
      async function request(op, args = {}, consent, signal = controller.current.signal) {
        // 固定发起操作时的实例，异步摘要、分片和确认均不得跨库续用。
        if (op !== 'status' && !instance) throw new Error('知识库未就绪')
        const response = await fetch('/api/wekbgo-harness', {
          method: 'POST', headers: { 'Content-Type': 'application/json' }, signal, keepalive: op === 'importCancel',
          body: JSON.stringify({ session: instance, root, op, args, consent }),
        })
        const result = await response.json()
        signal.throwIfAborted()
        if (!response.ok || result.error) throw new ManagementError(result.error || '管理服务未连接')
        if (result.targets) {
          if ((consent && !result.nextChannel) || !window.confirm(result.targets.join('\n'))) throw new Error('已取消')
          return request(op, args, result.token, signal)
        }
        return result.data ?? result
      }
      require('react').useEffect(() => {
        const ctl = controller.current = new AbortController()
        setConnectionError('')
        if (instance) importQueue.current = imports.connect(root, name, instance, request)
        return () => ctl.abort()
      }, [instance, root])
      useEffect(() => {
        if (instance && full) run('kb_list')
      }, [instance])
      useEffect(() => {
        if (['parsing','done'].includes(phase) && !selected && !search && tab === '文档') run('kb_list', listing.current)
      }, [phase])
      useEffect(() => {
        const poll = new AbortController()
        let timer
        async function refresh() {
          try {
            const status = await request('status', {}, undefined, poll.signal)
            if (poll.signal.aborted) return
            setConnectionError('')
            const id = status.root === root ? status.instance : ''
            if (instance !== id) {
              setItems([]); select(null); next(null); mark([]); showIssues([]); propose([]); pick([]); report('')
              setTab('文档'); setSearch(''); setFolder(''); setTag(''); setRecent(false); setTotal(0); lock(false)
              setInstance(id)
            }
            if (!id) report('知识库已切换，请重新打开')
            setJob(id ? status : {})
            timer = setTimeout(refresh, status.state === '进行中' ? 1000 : 6000)
          } catch (err) {
            if (!poll.signal.aborted) {
              setConnectionError(err instanceof ManagementError ? err.message : '管理服务未连接')
              timer = setTimeout(refresh, 6000)
            }
          }
        }
        refresh()
        return () => { poll.abort(); clearTimeout(timer) }
      }, [job.state, instance, root])
      async function run(op, args = {}) {
        if (busy || !instance) return
        const signal = controller.current.signal
        lock(true); report('')
        try {
          if (['kb_search','kb_list','kb_inspect'].includes(op)) { propose([]); pick([]) }
          const data = await request(op, args)
          if (op === 'suggestions') {
            const rows = data.items || suggestions.filter(item => item.applied == null && !args.ids.includes(item.id))
            propose([...rows, ...data.history]); pick([]); mark([]); showIssues([]); setItems([]); next(null)
            if (!rows.length && !data.history.length) report('暂无建议')
          } else if (op === 'organize') {
            const done = new Set(data.updates.filter(u => u.moved).map(u => u.path))
            mark([]); next(null); setItems([])
            const args = listing.current
            const updated = await request('kb_list', args)
            setItems(updated.items || []); setTotal(updated.total)
            next(updated.cursor ? { ...args, cursor: updated.cursor } : null)
            report('已归档 ' + done.size + ' 份' + (done.size === data.updates.length ? '' : ' · 部分文件有冲突，请重新读取'))
          } else if (op === 'kb_read' || op === 'review') select({ ...data, args })
          else if (op === 'kb_inspect') {
            if (data.notes != null) showIssues([
              ...(data.isolated || []).map(path => '孤立 · ' + path),
              ...(data.duplicates || []).map(group => '重复 · ' + group.join('、')),
              ...Object.entries(data.broken || {}).map(([path, links]) => path + ' → ' + links.join('、')),
              ...Object.entries(data.ambiguous || {}).map(([path, links]) => '歧义 · ' + path + ' → ' + links.join('、')),
            ].slice(0, 50))
            const labels = { layout: '版面', text: '文字', table: '表格', formula: '公式', image: '图像' }
            report(data.dimension ? '向量维度 ' + data.dimension : data.capabilities ? Object.entries(labels).map(([key, name]) => name + (!Object.hasOwn(data.capabilities,key) ? '未检测' : data.capabilities[key] == null ? '检测失败' : data.capabilities[key] ? '通过' : '未通过')).join(' · ')
              : '笔记 ' + data.notes + ' · 孤立 ' + (data.isolated?.length || 0) + ' · 重复 ' + (data.duplicates?.length || 0) + ' · 断链 ' + Object.keys(data.broken || {}).length)
          } else if (data.instance) setJob(data)
          else {
            const rows = data.items || data.results || []
            if (op === 'kb_list' && !args.cursor) listing.current = args
            setTotal(data.total ?? rows.length)
            mark([]); showIssues([])
            setItems(args.cursor ? items.concat(rows) : rows)
            next(data.cursor ? { ...args, cursor: data.cursor } : null)
            if (data.warning) report(data.warning)
            else if (!rows.length) report('暂无结果')
          }
        } catch (e) { if (!signal.aborted) report(e.message?.match(/^[\u4e00-\u9fa5]/) ? e.message : '操作失败') }
        finally { if (!signal.aborted) lock(false) }
      }
      async function chooseFiles(files, skipped = []) {
        if (busy || importing || !instance || (!files.length && !skipped.length)) return
        report('')
        try { await importQueue.current.prepare(files, skipped) }
        catch (error) { if (!controller.current.signal.aborted) report(error.message) }
      }
      async function dropFiles(event) {
        event.preventDefault()
        if (busy || importing || !instance || job.state === '进行中') return
        const signal = controller.current.signal
        lock(true)
        try {
          const result = await collectImportFiles(event)
          signal.throwIfAborted()
          await importQueue.current.prepare(result.files, result.skipped)
        } catch (error) { if (!signal.aborted) report(error.message) }
        finally { if (!signal.aborted) lock(false) }
      }
      const action = (name, op, args) => button(name, () => run(op, args), busy || !job.instance)
      function resultRow(row, i) {
        const previous = items[i - 1]
        const samePage = row.snippet && previous?.snippet && previous.path === row.path && previous.page === row.page
        const source = row.path + (row.page ? ' · 第 ' + row.page + ' 页' : '')
        const snippet = row.snippet?.replace(/^#{1,6}\s+/, '')
        return h('div', { key: [row.path, row.page, row.start, i].join(':'), className: 'kb-row' },
          row.path.startsWith('Inbox/') && row.revision && !row.page && h('input', { type: 'checkbox', 'aria-label': '归档 ' + row.path, checked: checked.includes(row), disabled: busy,
            onChange: e => mark(e.target.checked ? [...checked, row] : checked.filter(r => r !== row)) }),
          h('button', { type: 'button', disabled: busy, 'aria-label': snippet ? source + ' · ' + snippet : source,
            onClick: () => run('kb_read', { path: row.path, page: row.page, revision: row.revision || undefined,
              cursor: !row.kind && row.start >= 12000 ? String(Math.max(0, row.start - 200)) : undefined }) },
            full ? h('strong', null, icon('FileText'), row.title || directoryName(row.path)) : !samePage && source,
            full && h('small', null, [source, row.updated && new Date(row.updated).toLocaleDateString('zh-CN'), row.tags?.join(' · ')].filter(Boolean).join(' · ')),
            snippet && h('span', null, snippet)),
          row.cellParts?.length >= 2 && h('button', { type: 'button', className: 'kb-source', disabled: busy,
            onClick: () => run('kb_read', { path: row.path, page: row.cellParts[0].page, revision: row.revision }) },
            '第 ' + row.cellParts[0].page + ' 页'))
      }
      function reviewImage({ path, page, image, suspects, ratio }) {
        const src = 'data:image/png;base64,' + image
        return h('div', null,
          suspects?.map(({ row, column, reason, box }) => {
            const [left, top, right, bottom] = box
            const x = Math.max(0, left - .08), y = Math.max(0, top - .015)
            const width = Math.min(1, right + .08) - x, height = Math.min(1, bottom + .015) - y
            if (!(width > 0 && height > 0)) return null
            const label = '第 ' + row + ' 行第 ' + column + ' 列 · ' + reason
            return h('details', { key: row + '-' + column }, h('summary', { style: { cursor: 'pointer', paddingBlock: 6 } }, label),
              h('svg', { viewBox: [x*ratio, y, width*ratio, height].join(' '), role: 'img', 'aria-label': label, style: { display: 'block', width: '100%', maxWidth: 220 * width * ratio / height, overflow: 'hidden', marginInline: 'auto' } },
                h('image', { href: src, width: ratio, height: 1 }),
                h('rect', { x: left*ratio, y: top, width: (right-left)*ratio, height: bottom-top, fill: 'none', stroke: '#b45309', vectorEffect: 'non-scaling-stroke' })))
          }),
          h('img', { style: { maxWidth: '100%' }, src, alt: path + ' · 第 ' + page + ' 页' }))
      }
      const scope = { ...(folder.trim() && { folder: folder.trim() }), ...(tag.trim() && { tag: tag.trim() }) }
      const find = () => run(search.trim() ? 'kb_search' : 'kb_list', search.trim() ? { query: search.trim(), mode, ...scope } : { ...scope, mode: recent ? 'recent' : undefined })
      function navigate(name) {
        setTab(name); setItems([]); setTotal(0); next(null); mark([]); showIssues([]); propose([]); pick([]); report('')
        if (name === '文档') find()
        if (name === '收件箱') run('kb_list', { folder: 'Inbox' })
        if (name === '整理') run('suggestions')
      }
      const browsing = !full || tab === '文档'
      const organizing = !full || tab === '整理'
      const tasks = !full || tab === '任务与索引'
      const blocked = busy || !instance
      const importer = h('div', { className: 'kb-actions' },
        h('input', { ref: filePicker, hidden: true, type: 'file', multiple: true, 'aria-label': '选择导入文件', onChange: e => { const files = Array.from(e.target.files); e.target.value = ''; chooseFiles(files) } }),
        h('input', { ref: folderPicker, hidden: true, type: 'file', multiple: true, webkitdirectory: '', 'aria-label': '选择导入文件夹', onChange: e => { const files = Array.from(e.target.files); e.target.value = ''; chooseFiles(files) } }),
        h('button', { type: 'button', className: 'wk-primary', onClick: () => filePicker.current.click(), disabled: blocked || importing || job.state === '进行中' }, icon('Upload'), '导入文件'),
        button('导入文件夹', () => folderPicker.current.click(), blocked || importing || job.state === '进行中'))
      return h('section', { className: 'kb-manager', onDragOver: event => event.preventDefault(), onDrop: dropFiles },
        selected ? h('div', { className: 'wk-reader' }, button('返回', () => select(null), busy), h('h3', null, selected.path, selected.page && ' · 第 ' + selected.page + ' 页'),
          selected.continuationReview && h('output', null, selected.continuationReview),
          selected.image
            ? reviewImage(selected)
            : h('pre', { key: selected.args.cursor }, selected.content),
          h('div', { className: 'kb-actions' },
            Number(selected.args.cursor) > 0 && action('上一段', 'kb_read', { ...selected.args, revision: selected.revision, cursor: String(Math.max(0, Number(selected.args.cursor) - 12000)) }),
            selected.cursor && action('下一段', 'kb_read', { ...selected.args, revision: selected.revision, cursor: selected.cursor }))) : [
          full && h('div', { className: 'wk-bar wk-filter', key: 'tabs' }, h('div', { className: 'wk-segments' },
            ['文档','收件箱','整理','任务与索引'].map(name => h('button', { type: 'button', key: name, disabled: blocked,
              'aria-pressed': tab === name, onClick: () => navigate(name) }, name, name === '任务与索引' && job.state === '进行中' && ' · 进行中'))), importer),
          browsing && h('div', { className: 'kb-actions', key: 'search' },
            h('input', { type: 'search', value: search, 'aria-label': '检索知识库', placeholder: '检索知识库', onChange: e => setSearch(e.target.value), onKeyDown: e => {
              if (e.key === 'Enter') { e.preventDefault(); if (!e.nativeEvent.isComposing && e.keyCode !== 229) find() }
            } }), button(search.trim() ? '检索' : '目录', find, blocked),
            full && tool('SlidersHorizontal', '筛选', () => setFilters(!filters), blocked, filters),
            full && !search.trim() && h('select', { 'aria-label': '资料排序', value: recent ? 'recent' : '', disabled: blocked, onChange: e => {
              setRecent(!!e.target.value); run('kb_list', { ...scope, mode: e.target.value || undefined })
            } }, h('option', { value: '' }, '按路径'), h('option', { value: 'recent' }, '最近更新')),
            full && h('div', { className: 'wk-segments' }, tool('List','列表', () => setGrid(false), false, !grid), tool('LayoutGrid','网格', () => setGrid(true), false, grid))),
          full && browsing && filters && h('div', { className: 'kb-actions', key: 'filters' },
            h('input', { value: folder, 'aria-label': '相对目录', placeholder: '相对目录', onChange: e => setFolder(e.target.value) }),
            h('input', { value: tag, 'aria-label': '标签', placeholder: '标签', onChange: e => setTag(e.target.value) }),
            h('select', { 'aria-label': '检索方式', value: mode, onChange: e => setMode(e.target.value) }, h('option', { value: 'hybrid' }, '混合检索'), h('option', { value: 'keyword' }, '关键词检索')),
            button('应用', find, blocked), button('重置', () => { setFolder(''); setTag(''); setMode('hybrid'); setSearch(''); setRecent(false); run('kb_list') }, blocked)),
          organizing && h('div', { className: 'kb-actions', key: 'browse' },
            !full && importer, !full && action('最近更新', 'kb_list', { mode: 'recent' }), !full && action('收件箱', 'kb_list', { folder: 'Inbox' }), action('检查', 'kb_inspect'), action('整理建议', 'suggestions')),
          organizing && suggestions.length > 0 && h('div', { className: 'kb-results', key: 'suggestions' }, suggestions.map((row, i) =>
            h('label', { key: row.id + i, className: 'kb-row' }, row.applied == null && h('input', { type: 'checkbox', checked: picks.includes(row.id), disabled: busy,
              onChange: e => pick(e.target.checked ? [...picks, row.id] : picks.filter(id => id !== row.id)) }),
              h('span', null, row.kind + ' · ' + row.path, row.applied != null && (row.applied ? ' · 已完成' : ' · 版本冲突'),
                h('br'), row.kind === '重复笔记' ? '保留 ' + row.target : row.before, ' → ', row.after))),
            picks.length > 0 && action('确认整理', 'suggestions', { ids: picks })),
          issues.length > 0 && h('ul', { className: 'kb-results', key: 'issues' }, issues.map((v, i) => h('li', { key: i }, v))),
          checked.length > 0 && h('div', { key: 'review' }, action('预览归档', 'organize', { moves: checked.map(row => ({ from: row.path, to: '归档/' + row.path.slice(6), revision: row.revision })) })),
          full && (browsing || tab === '收件箱') && h('small', { key: 'count' }, '共 ' + total + ' 条'),
          h('div', { className: 'kb-results' + (grid && browsing ? ' wk-grid' : ''), key: 'items' }, items.map(resultRow), cursor && action('更多', 'kb_list', cursor)),
          tasks && h('div', { className: 'kb-actions', key: 'job' }, action('检测向量模型','kb_inspect',{probe:'embedding'}), job.state === '进行中' ? action('取消任务', 'cancel', { id: job.id }) : action('重建索引', 'kb_reindex'),
            job.method !== 'kb_update' && ['已取消','已中断','待复核','失败'].includes(job.state) && action('重试', job.method, job.path ? { path: job.path } : { mode: job.mode })),
          tasks && job.state && h('div', { className: 'kb-job', key: 'progress', role: 'status' },
            h('span', null, [job.path || '重建索引', job.state, job.state === '进行中' && job.stage, job.total && job.done + ' / ' + job.total,
              job.calls && '调用 ' + job.calls + ' 次', job.usage?.inputReports && '输入 ' + job.usage.inputTokens + ' 词元' + (job.usage.inputReports < job.calls ? '（部分）' : ''),
              job.outputTokens && (job.usage?.outputReports === job.calls ? '输出 ' : '输出预算已用 ') + job.outputTokens + ' 词元', job.cached && '复用 ' + job.cached + ' 页',
              job.embeddings && '向量化 ' + job.embeddings + ' 段', job.reused && '复用 ' + job.reused + ' 段', job.reason, job.warning].filter(Boolean).join(' · ')),
            job.state === '进行中' && h('progress', job.total ? { value: job.done, max: job.total } : {}),
            job.report?.review && h('div', null, Object.entries(Array.isArray(job.report.review) ? { [job.path]: job.report.review } : job.report.review).map(([path,pages]) => pages.length ? h('div', { key: path }, path + ' · 待复核',
              h('div', { className: 'kb-actions' }, pages.map(page => h('button', { key: page, type: 'button', disabled: busy, onClick: () => run('review', { path, page, id: job.id }) }, '第 ' + page + ' 页')))) : null))),
          tasks && compatible && h('div', { className: 'kb-actions', key: 'test' }, h('select', { value: probe, 'aria-label': '检测内容', onChange: e => setProbe(e.target.value) },
            Object.entries({ basic: '版面与文字', full: '全部', image: '图像', table: '表格', formula: '公式' }).map(([k,v]) => h('option',{key:k,value:k},v))), action('检测 MinerU','kb_inspect',{probe})),
        ], h('output', null, connectionError || (busy ? '处理中' : message)))
    }
    async function settingsRequest(op, args, signal, consent, root, session) {
      const response = await fetch('/api/wekbgo-harness', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ op, args, consent, root, session }), signal,
      })
      const data = await response.json()
      signal?.throwIfAborted()
      if (!response.ok || data.error) throw new Error(data.error || '管理服务未连接')
      return data
    }
    function Credential({ channel, name, disabled, change }) {
      const [info, setInfo] = useState()
      const [status, update] = useState('')
      const [saving, lock] = useState(false)
      require('react').useEffect(() => {
        const controller = new AbortController()
        settingsRequest('credential', { channel, name }, controller.signal).then(setInfo, () => update('凭据不可用'))
        return () => controller.abort()
      }, [channel, name])
      async function store(e) {
        const input = e.currentTarget.previousElementSibling
        if (!input.value || saving || !info?.writable) return
        if (info.configured && !window.confirm('更新凭据？')) return
        lock(true)
        try {
          const saved = await settingsRequest('credential', { channel, name: info.name, replace: info.configured, value: input.value })
          if (!saved.saved) throw new Error()
          setInfo(saved)
          if (!name) change(saved.name)
          update('凭据已保存')
        } catch { update('保存失败') } finally { input.value = ''; lock(false) }
      }
      return h('div', { className: 'kb-actions' },
        name && button('停用凭据', () => change(''), disabled || saving),
        info?.writable && h('input', { type: 'password', disabled: disabled || saving, 'aria-label': '密钥', placeholder: '密钥', autoComplete: 'new-password' }),
        info?.writable && button('保存凭据', store, disabled || saving),
        info?.configured && !name && button('使用已存凭据', () => change(info.name), disabled || saving),
        h('output', null, status || (info && (info.configured ? '已配置' : '未配置'))))
    }
    function VisionPicker({ current, disabled, change, manual }) {
      const [models, setModels] = useState([])
      const [status, report] = useState('')
      const [busy, lock] = useState(false)
      const provider = current.visionProvider, model = current.visionModel
      require('react').useEffect(() => {
        const controller = new AbortController()
        settingsRequest('visionModels', {}, controller.signal).then(result => setModels(result.models), () => {})
        return () => controller.abort()
      }, [])
      const index = models.findIndex(m => m.provider === provider && m.model === model)
      async function probe() {
        if (!window.confirm('发送测试图片到 ' + provider + ' · ' + model + '？')) return
        lock(true)
        try {
          const result = await settingsRequest('probeVision', { provider, model })
          report(result.ok ? '检测通过' : '检测失败')
        } catch { report('检测失败') } finally { lock(false) }
      }
      return h('div', null, models.length > 0 && h('label', null, h('span', null, '图像模型'),
        h('select', { disabled: busy || disabled, value: index < 0 && (provider || model) ? 'manual' : index,
          onChange: e => { const route = models[e.target.value]; report(''); change(route?.provider || '', route?.model || '') } },
        h('option', { value: -1 }, '跟随会话'), index < 0 && (provider || model) && h('option', { value: 'manual' }, '自定义'),
        ...models.map((m, i) => h('option', { key: i, value: i }, m.label)))),
        (!models.length || index < 0 && (provider || model)) && manual,
        provider && model && h('div', { className: 'kb-actions' }, button('测试图片', probe, disabled || busy), h('output', null, status)))
    }
    function Settings({ form, ctx, standalone, onDirty, onSaving, sharedImports }) {
      const localImports = useImports()
      const imports = sharedImports || localImports
      const [version, setVersion] = useState('')
      useEffect(() => {
        const controller = new AbortController()
        settingsRequest('version', {}, controller.signal).then(data => setVersion(data.version), () => {})
        return () => controller.abort()
      }, [])
      const [section, choose] = useState('基本信息')
      const [manage, open] = useState('')
      const [editor, setEditor] = useState(null)
      const [draft, setDraft] = useState({})
      const [base, setBase] = useState()
      const [message, setMessage] = useState('')
      const [busy, setBusy] = useState(false)
      const dirty = !!Object.keys(draft).length
      const pending = useRef()
      useEffect(() => () => pending.current?.abort(), [])
      useEffect(() => { onDirty?.(dirty) }, [dirty, onDirty])
      useEffect(() => { setMessage('') }, [form?.state?.value.root])
      if (!form?.state || form.state.status !== 'ready') return h('p', { role: 'status' }, '设置未就绪')
      const { value, writable, revision } = form.state
      if (value.configVersion != null && value.configVersion !== 1) return h('p', { role: 'alert' }, '配置版本不兼容')
      const rows = catalog(value)
      const managed = rows.find(item => item.root === manage)
      const disabled = dirty || busy || !writable
      const showEditor = row => setEditor({ row, revision })
      async function saveLibrary(item) {
        if (disabled) return
        if (editor.revision !== revision) return setEditor({ ...editor, error: '设置已更新，请重新打开' })
        setBusy(true); onSaving?.(true)
        try {
          const next = editor.row ? rows.map(row => row.root === item.root ? item : row) : [...rows, item]
          await saveLibraries(form, next, !editor.row && item)
          setEditor(null)
          if (!editor.row) open(item.root)
        } catch (err) { setEditor({ ...editor, error: err.message }) }
        finally { setBusy(false); onSaving?.(false) }
      }
      const current = { mineruSkipTlsVerify: true, keepImages: true, keepTables: true, windowsCompatibility: false, ...value, ...draft }
      const edit = (key, next, extra) => {
        setBase(prev => prev || { revision, value })
        const resetConsent = key === 'mineruMode' || key === 'parser'
        setDraft(prev => ({ ...prev, [key]: next, ...extra, ...(resetConsent && { parseAll: false }) }))
        setMessage('')
      }
      const field = (key, label, choices, attrs = {}) => {
        const input = { name: key, disabled: !writable || busy, ...attrs }
        const check = typeof current[key] === 'boolean'
        if (check) Object.assign(input, { type: 'checkbox', checked: current[key], onChange: e => edit(key, e.target.checked) })
        else Object.assign(input, { value: current[key] ?? '', onChange: e => edit(key, attrs.type === 'number' ? e.target.valueAsNumber : e.target.value) })
        return h('label', { key }, h('span', null, label), choices
          ? h('select', input, Object.entries(choices).map(([id, title]) => h('option', { key: id, value: id }, title)))
          : h('input', input))
      }
      const compatible = current.parser === 'mineru' && current.mineruMode === 'compatible'
      const secret = key => h(Credential, { key: key + current[key + 'Credential'], channel: key, name: current[key + 'Credential'], change: name => edit(key + 'Credential', name), disabled: busy || !writable })
      const picker = globalThis.__DSH_DIRECTORY_PICKER__ || ctx.get?.('uiWorkspace')
      const addresses = {
        mineru: compatible ? ['https://mineru.example.com/v1', '自动补全 /chat/completions'] : ['http://127.0.0.1:8000', '服务根地址，不含 /v1 或 /file_parse'],
        layout: ['https://layout.example.com/predict', '完整接口地址，包含布局服务的请求路径'],
        embedding: current.embeddingProvider === 'ollama' ? ['http://127.0.0.1:11434', '服务根地址，自动补全 /api/embed'] : ['https://api.openai.com/v1', '自动补全 /embeddings'],
        rerank: ['https://api.example.com/v1/rerank', '完整接口地址，包含重排服务的请求路径'],
      }
      const channel = (key, model = true) => [
        field(key + 'Url', key === 'layout' ? '布局服务地址' : '服务地址', null, {
          type: 'url', required: true, placeholder: addresses[key][0], 'aria-description': addresses[key][1],
        }),
        h('small', { key: key + '-url-format', className: 'wk-url-format' }, addresses[key][1]),
        model && field(key + 'Model', '模型名称', null, { required: true }),
        secret(key),
      ]
      async function save(event) {
        event.preventDefault()
        if (busy || !writable) return
        const ops = Object.entries(draft).filter(([key, v]) => value[key] !== v).map(([key, v]) => ({ op: 'set', path: [key], value: v }))
        if (!ops.length) return
        if (current.parser === 'mineru' && current.mineruMode === 'cloud' && !current.mineruCredential) { setMessage('请先保存凭据'); return }
        if (current.parser === 'mineru' && ['self', 'cloud'].includes(current.mineruMode) && !current.parseAll) { setMessage('请确认原件上传范围'); return }
        if (base.revision !== revision) {
          const labels = Array.from(event.currentTarget?.querySelectorAll('label') || [])
            .filter(label => { const name = label.querySelector('[name]')?.name; return name && base.value[name] !== value[name] })
            .map(label => label.querySelector('span').textContent)
          setMessage('设置已更新，未保存' + (labels.length ? ' · ' + [...new Set(labels)].join('、') : ''))
          return
        }
        if (ops.some(op => op.path[0].startsWith('embedding') || op.path[0] === 'queryPrefix') && !window.confirm('更改向量模型后需要重建索引，继续保存？')) return
        const controller = pending.current = new AbortController()
        setBusy(true); onSaving?.(true)
        try {
          const root = ops.find(op => op.path[0] === 'root')
          if (root) {
            const rows = catalog(value)
            const existing = rows.find(row => row.root === root.value)
            let path
            try { path = await checkedRoot(root.value, rows.filter(row => row !== existing), controller.signal) }
            catch (err) { setMessage(err.message); return }
            if (controller.signal.aborted || !path) return
            root.value = existing?.root || path
            ops.push(setting('libraries', existing ? rows : [...rows, { root: path, name: directoryName(path) }]))
            ops.push(setting('librariesInitialized', true))
          }
          let validation = await settingsRequest('validateSettings', draft, controller.signal)
          if (validation.layout) {
            if (!window.confirm('发送一张合成样张检测布局服务？\n' + validation.layout)) return
            setMessage('正在检测布局服务')
            validation = await settingsRequest('probeLayout', {}, controller.signal, validation.consent)
          }
          if (!validation.ok) { setMessage(validation.error || '设置无效'); return }
          controller.signal.throwIfAborted()
          if (!await form.mutate(ops, base.revision)) { setMessage('未保存，请重新载入设置'); return }
          setBase(null); setDraft({}); setMessage('已保存')
        } catch (err) {
          if (!controller.signal.aborted) setMessage(err.message || '保存失败')
        } finally { setBusy(false); onSaving?.(false) }
      }
      const sections = { 基本信息: 'Folder', 文档解析: 'ScanText', 混合检索: 'Search', 重排: 'Layers' }
      const group = (name, ...fields) => h('fieldset', { 'data-group': name, hidden: standalone && name !== section }, h('legend', null, name), ...fields.flat())
      return h('form', { className: 'wk-app wekbgo-settings' + (standalone ? ' wk-standalone' : ''), onSubmit: save,
        onInvalid: e => { if (standalone) choose(e.target.closest('fieldset').dataset.group) } },
        h('style', null, css),
        standalone && h('nav', null, Object.entries(sections).map(([name, glyph]) => h('button', { type: 'button', key: name,
          'aria-pressed': section === name, onClick: () => choose(name) }, icon(glyph), name))),
        group('基本信息',
          h('div', { className: 'wk-bar' }, h('strong', null, '知识库'),
            h('button', { type: 'button', disabled, onClick: () => showEditor(null) }, icon('FolderPlus'), '新建知识库')),
          editor && h(LibraryEditor, { ctx, row: editor.row, busy, error: editor.error, close: () => setEditor(null), save: saveLibrary }),
          h('div', { className: 'wk-catalog' }, rows.map(row => h('div', { key: row.root, className: 'wk-library' },
            icon('Folder', 18), h('div', null, h('strong', null, row.name), h('small', { title: row.root }, row.root)),
            button(manage === row.root ? '收起' : '管理知识库', () => open(manage === row.root ? '' : row.root), dirty || busy),
            h(LibraryActions, { row, revision, disabled, edit: () => showEditor(row) }))),
            !rows.length && h('span', { className: 'wk-muted' }, '暂无知识库')),
          managed && !dirty && h(Manager, { key: managed.root, root: managed.root, name: managed.name, imports, compatible }),
          rows.length > 0 && field('root', '默认知识库目录', null, { required: true, placeholder: rootExample, list: 'wk-roots' }),
          h('datalist', { id: 'wk-roots' }, rows.map(row => h('option', { key: row.root, value: row.root }, row.name))),
          field('windowsCompatibility', 'Windows 兼容模式'),
          version && h('small', null, 'WeKBGo-Harness v' + version),
          h('div', { className: 'kb-actions' },
            rows.length > 0 && picker && button('选择目录', async () => {
              try { const path = await (picker.pick ? picker.pick() : picker.pickDirectory()); if (path) edit('root', path) }
              catch { setMessage('无法打开目录') }
            }, busy || !writable))),
        group('文档解析', field('parser', '复杂文档解析', { auto: '自动选择', local: '仅本地解析', vlm: '视觉模型', mineru: 'MinerU' }),
          field('keepImages', '保留图片引用'), field('keepTables', '保留表格结构'),
          current.parser === 'mineru' && field('mineruMode', '接入方式', { compatible: 'OpenAI 兼容接口', self: '自部署服务', cloud: '官方云服务', local: '本地组件' }),
          current.parser === 'mineru' && ['compatible','self'].includes(current.mineruMode) && channel('mineru', compatible),
          current.parser === 'mineru' && ['compatible','self'].includes(current.mineruMode) && field('mineruSkipTlsVerify', '跳过 TLS 证书校验'),
          current.parser === 'mineru' && current.mineruMode === 'cloud' && secret('mineru'),
          compatible && field('mineruLayout', '版面分析', { auto: '自动选择', native: 'MinerU', local: '本地模型', service: '独立服务', vision: '视觉模型', page: '整页识别' }),
          compatible && current.mineruLayout === 'local' && field('layoutModel', '布局模型文件', null, { required: true, pattern: '.*[.]onnx', placeholder: 'D:\\Models\\layout.onnx' }),
          compatible && current.mineruLayout === 'service' && channel('layout', false),
          (current.parser === 'vlm' || compatible && current.mineruLayout === 'vision') && h(VisionPicker, {
            current, disabled: busy || !writable, change: (provider, model) => edit('visionProvider', provider, { visionModel: model }),
            manual: [field('visionProvider', '视觉模型提供方'), field('visionModel', '视觉模型')],
          }),
          current.parser === 'vlm' && field('visionEdge', '分区边长（像素）', null, { type: 'number', min: 256, max: 4096, required: true }),
          current.parser === 'vlm' && field('reviewPreset', '复核智能体预设'),
          (current.parser === 'vlm' || compatible && current.mineruLayout === 'vision') && field('outputBudget', '输出词元上限', null, { type: 'number', min: 256, max: 2097152, required: true }),
          (compatible || current.parser === 'vlm') && [field('parseAll', '增强全部页面'), field('parseBudget', '最多调用次数', null, { type: 'number', min: 1, max: 512, required: true })],
          current.parser === 'mineru' && ['cloud','self'].includes(current.mineruMode) && field('parseAll', '允许上传完整原件'),
          current.parser === 'mineru' && current.mineruMode === 'cloud' && field('parseBudget', '最多上传分片数', null, { type: 'number', min: 1, max: 512, required: true })),
        group('混合检索', field('embeddingProvider', '向量模型来源', { local: '本地', bge: '本地语义检索 · BGE', openai: 'OpenAI 兼容接口', ollama: 'Ollama' }),
          current.embeddingProvider === 'local' ? field('embeddingPackage', '自定义模型目录', null, { placeholder: 'D:\\Models\\bge（留空使用词形匹配）' }) : current.embeddingProvider !== 'bge' && channel('embedding'),
          ['openai','ollama'].includes(current.embeddingProvider) && [field('embeddingTokenizer', '分词器文件', null, { placeholder: 'D:\\Models\\bge\\tokenizer.json' }), current.embeddingTokenizer && [
            field('embeddingLimit', '输入词元上限', null, { type: 'number', min: 8, max: 1048576, required: true }), field('queryPrefix', '查询前缀')]],
          current.embeddingProvider === 'local' && current.embeddingPackage && !current.embeddingPackage.includes('#sha256=') && field('embeddingDigest', '清单校验值', null, { required: true, pattern: '[0-9a-fA-F]{64}' }),
          field('queryExpansion', '扩展查询')),
        group('重排', field('rerank', '重排检索结果'), current.rerank && channel('rerank')),
        imports.panels(rows),
        h('footer', null, h('span', { role: 'status' }, message),
          h('button', { type: 'reset', disabled: busy, onClick: e => { e.preventDefault(); setBase(null); setDraft({}); setMessage('') } }, '重置'),
          h('button', { type: 'submit', disabled: busy || !writable || !Object.keys(draft).length }, busy ? '保存中' : '保存')))
    }
    // 与 frontend/public/brand/theme.css 和 resource-card.less 同步，样式只作用于插件。
    const css = `
      .wk-app{--app-page: #f4f7f6;--app-surface: #fff;--app-brand-ink: #1f3633;--app-brand-gold: #c2a378;--app-brand: #2f6259;--app-on-brand: #fff;--app-selection: #e5efec;--app-body: #263b37;--app-subtle: #526d68;--app-divider: #dce6e2;color:var(--app-body);background:var(--app-surface);font:14px/1.55 system-ui,sans-serif;letter-spacing:0;overflow-wrap:anywhere;min-width:0;container-type:inline-size}
      :is([data-ds-theme=dark],[data-theme=dark],[data-ds-color-scheme=dark],.dark) .wk-app{--app-page: #111c1a;--app-surface: #1b2927;--app-brand-ink: #dcefe9;--app-brand-gold: #d6b88c;--app-brand: #9ccfc1;--app-on-brand: #152320;--app-selection: #263f39;--app-body: #d4e3df;--app-subtle: #a0beb6;--app-divider: #344c46;color-scheme:dark}
      @media(prefers-color-scheme:dark){html:not([data-ds-theme=light]):not([data-theme=light]) .wk-app{--app-page: #111c1a;--app-surface: #1b2927;--app-brand-ink: #dcefe9;--app-brand-gold: #d6b88c;--app-brand: #9ccfc1;--app-on-brand: #152320;--app-selection: #263f39;--app-body: #d4e3df;--app-subtle: #a0beb6;--app-divider: #344c46;color-scheme:dark}}
      .wk-app *,.wk-app{box-sizing:border-box}
      .wk-app [hidden]{display:none!important}
      .wk-panel{width:100%;height:100%;flex:1;min-height:0;overflow:auto}
      .wk-content{padding:20px 28px 36px}
      .wk-app.wk-chat{container-type:normal;display:inline-flex;background:transparent;flex:none}
      .wk-chat .wk-trigger{border:0;background:transparent;min-height:28px;padding:4px 6px;color:var(--app-subtle)}
      .wk-trigger span{max-width:90px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
      .wk-chat button[aria-pressed=true]{color:var(--app-brand);background:var(--app-selection)}
      .wk-app.wk-chat dialog{width:min(480px,94%)}
      .wk-list{display:grid;grid-template-columns:minmax(0,1fr);gap:10px;padding-top:14px}
      .wk-list label{display:flex;gap:10px;align-items:center;cursor:pointer;padding:6px;border-radius:6px}
      .wk-list label:hover{background:var(--app-page)}
      .wk-list label span{min-width:0;overflow-wrap:anywhere}
      .wk-list small{display:block;font-size:12px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;direction:rtl;text-align:left}
      @media(max-width:760px){.wk-trigger span{display:none}}
      .wk-app :is(h1,h2,h3,strong,.wk-tools,.wk-bar,.wk-crumb,.kb-actions,footer,.wk-segments,.wk-search,.wk-link small){display:flex;align-items:center;gap:8px;min-width:0}
      .wk-app :is(h1,h2,h3){font-weight:600;font-size:18px;line-height:1.35;margin:0;color:var(--app-brand-ink)}
      .wk-app h1{font-size:24px}
      .wk-app svg{flex:none}
      .wk-app .wk-bar{justify-content:space-between;flex-wrap:wrap}
      .wk-app .wk-tools,.wk-app .kb-actions,.wk-app footer,.wk-app .wk-segments{flex-wrap:wrap}
      .wk-app :is(small,.wk-group,.wk-summary,.wk-muted,output){color:var(--app-subtle);font-size:13px}
      .wk-app :is(button,input,select,textarea){font:inherit;font-size:13px;color:inherit;min-width:0;max-width:100%;min-height:32px;padding:5px 10px;border:1px solid var(--app-divider);border-radius:6px;background:var(--app-surface)}
      .wk-app button{display:inline-flex;align-items:center;justify-content:center;gap:6px;cursor:pointer;line-height:1.45}
      .wk-app button:disabled{opacity:.6;cursor:default}
      .wk-app button:enabled:hover{background:var(--app-page);border-color:var(--app-subtle)}
      .wk-app :focus-visible{outline:2px solid var(--app-brand);outline-offset:1px}
      .wk-app button:is(.wk-primary,[type=submit]){background:var(--app-brand);color:var(--app-on-brand);border-color:transparent}
      .wk-app button:is(.wk-primary,[type=submit]):enabled:hover{background:var(--app-brand-ink)}
      .wk-app .wk-primary:focus-visible{outline-offset:3px}
      .wk-app :is(.wk-icon,.wk-group,.wk-crumb button,nav button){background:transparent;border:0;padding:4px}
      .wk-app .wk-icon{width:32px;height:32px;color:var(--app-subtle)}
      .wk-app :is(.wk-icon,nav button)[aria-pressed=true]{background:var(--app-selection);color:var(--app-brand)}
      .wk-filter{margin:16px 0 12px;border-bottom:1px solid var(--app-divider);padding-bottom:12px}
      .wk-app .wk-segments{padding:3px;background:var(--app-page);border-radius:8px;gap:2px}
      .wk-app .wk-segments button{background:transparent;border:0;min-height:26px;padding:3px 10px;color:var(--app-subtle)}
      .wk-app .wk-segments button[aria-pressed=true]{background:var(--app-surface);color:var(--app-brand);box-shadow:0 1px 3px #121e1b20}
      .wk-app .wk-segments small{font-size:12px}
      .wk-app .wk-search{position:relative;width:min(260px,100%)}
      .wk-search svg{position:absolute;left:10px;color:var(--app-subtle)}
      .wk-app .wk-search input{width:100%;padding-left:32px;border-color:var(--app-subtle)}
      .wk-app .wk-group{padding-inline:3px;margin-bottom:4px}
      .wk-app section+section{margin-top:16px}
      .wk-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(100%,260px),1fr));gap:16px}
      .wk-card{position:relative;min-width:0}
      .wk-app .wk-link{display:flex;flex-direction:column;align-items:stretch;gap:6px;width:100%;min-height:146px;height:100%;border-radius:10px;text-align:left;padding:16px}
      .wk-app .wk-link:enabled:hover{background:var(--app-surface);box-shadow:0 3px 10px #172a240d}
      .wk-card strong{min-height:28px;padding-right:62px;font-size:15px}
      .wk-card strong span{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
      .wk-summary,.wk-panel .kb-row button:not(.kb-source)>span{display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;line-height:20px}
      .wk-link small{margin-top:auto;flex-wrap:wrap}
      .wk-link time{margin-left:auto;font-size:12px}
      .wk-app .wk-card .wk-tools{position:absolute;top:16px;right:12px;gap:0}
      .wk-card button.wk-icon{width:28px;min-height:28px;height:28px}
      .wk-empty{display:grid;justify-items:center;gap:12px;padding:48px 0}
      .wk-app dialog{width:min(840px,94%);max-height:90dvh;overflow:auto;padding:20px;margin:auto;border:1px solid var(--app-divider);border-radius:8px;background:var(--app-surface);color:inherit;box-shadow:0 12px 48px #0002}
      .wk-app dialog::backdrop{background:#08141055}
      .wk-app dialog:has(.wk-editor){width:min(480px,94%)}
      .wk-app dialog header{padding-bottom:12px;border-bottom:1px solid var(--app-divider)}
      .wk-editor{display:grid;gap:12px;margin-top:16px}
      .wk-editor label{display:grid;gap:6px}
      .wk-editor textarea{resize:vertical}
      .wk-editor>button{justify-self:start}
      .wk-app footer{justify-content:flex-end;gap:10px;padding:14px 0 0;border-top:1px solid var(--app-divider)}
      .wk-app footer span{margin-right:auto;font-size:13px;color:var(--app-subtle)}
      .wk-app [role=alert]{color:light-dark(#a52c24,#ffaca1)}
      .wk-app .kb-actions{margin:12px 0}
      .wk-app .kb-actions input:not([type=checkbox]){flex:1 1 150px}
      .wk-app input[type=checkbox]{width:16px;height:16px;min-height:16px;accent-color:var(--app-brand);flex:none}
      .wk-app .kb-row{display:flex;align-items:center;gap:8px;min-width:0;border-bottom:1px solid var(--app-divider)}
      .wk-app .kb-row button:not(.kb-source){display:grid;flex:1;justify-content:stretch;text-align:left;padding:12px 8px;gap:4px;border:0;overflow-wrap:anywhere;font-size:14px}
      .wk-app .wk-grid .kb-row{border:1px solid var(--app-divider);border-radius:8px;padding:4px;align-items:stretch;flex-wrap:wrap}
      .wk-app .kb-row strong{font-size:14px}
      .wk-app .kb-row small{font-size:12px}
      .wk-app .kb-results{margin:10px 0}
      .wk-app label.kb-row{display:flex;cursor:pointer;padding:12px 4px}
      .wk-app .kb-job{line-height:1.8;margin:16px 0}
      .wk-app .wk-more{position:relative;display:flex;align-items:center}
      .wk-app .wk-menu{position:absolute;right:0;top:calc(100% + 4px);z-index:8;background:var(--app-surface);padding:4px;border:1px solid var(--app-divider);box-shadow:0 5px 18px #102c261a;border-radius:8px;width:148px}
      .wk-app .wk-menu button{width:100%;justify-content:flex-start;gap:10px;border:0;min-height:34px}
      .wk-app .wk-danger,.wk-app .failed,.wk-app .interrupted{color:light-dark(#b22c26,#ffaca1)}
      .wk-app button.wk-destructive{background:#af3029;color:white;border-color:transparent}
      .wk-app button.wk-destructive:enabled:hover{background:#912821}
      .wk-catalog{margin:4px 0 14px}
      .wk-catalog>span{display:block;padding:16px 0}
      .wk-library{display:grid;align-items:center;grid-template-columns:auto minmax(0,1fr) auto auto;gap:10px;padding:12px 0;border-bottom:1px solid var(--app-divider)}
      .wk-library>svg,.wk-card strong>svg,.wk-import-head svg{color:var(--app-brand)}
      .wk-library small,.wk-progress .wk-tools small,.wk-import-list li span:first-child{display:block;overflow:hidden;white-space:nowrap;text-overflow:ellipsis}
      .wk-app .wk-dock{position:fixed;z-index:12;right:24px;bottom:24px;width:min(380px,calc(100vw - 32px));max-height:calc(100dvh - 48px);overflow:auto;border-radius:12px;box-shadow:0 12px 36px #132c241c}
      .wk-app .wk-progress{padding:16px;background:var(--app-surface);border:1px solid var(--app-divider);border-radius:12px}
      .wk-progress h3{font-size:15px}
      .wk-progress .wk-tools small{max-width:130px}
      .wk-progress .wk-bar{gap:6px}
      .wk-app .wk-preview{width:min(600px,94%);padding:20px 24px}
      .wk-import-head{padding-block:16px 6px}
      .wk-import .wk-segments{margin-top:12px;width:fit-content}
      .wk-app .wk-import .wk-segments button{font-size:12px;padding-inline:8px}
      .wk-import-list{list-style:none;margin:10px 0;padding:0;max-height:min(320px,39dvh);overflow:auto;overscroll-behavior:contain}
      .wk-progress .wk-import-list{max-height:min(246px,36dvh)}
      .wk-import-list li{display:grid;grid-template-columns:auto minmax(0,1fr) auto auto;gap:10px;align-items:center;padding:10px 6px;border-bottom:1px solid var(--app-divider);font-size:13px}
      .wk-import-list li:last-child{border:0}
      .wk-import-list svg{color:var(--app-subtle)}
      .wk-import-list li small{font-size:12px;display:block}
      .wk-import .wk-status{color:var(--app-subtle);font-size:12px}
      .wk-import :is(.done,.running,.uploading){color:var(--app-brand);font-weight:600}
      .wk-import .review{color:light-dark(#966212,#ebbd77)}
      .wk-import .wk-pages{margin:8px 0 14px}
      .wk-import .wk-pages button{border:0;color:var(--app-brand);padding-inline:4px}
      .wk-import .wk-recipient{font-size:13px;margin-bottom:6px}
      .wk-import>small{display:block;margin-bottom:10px}
      .wk-import progress{display:block;margin:10px 0}
      @media(max-width:640px){.wk-app .wk-dock{right:16px;bottom:16px}.wk-app .wk-import .wk-segments button{padding-inline:5px}.wk-import-list li{gap:6px;padding-inline:0}}
      .wk-app progress{width:100%;height:6px;accent-color:var(--app-brand)}
      .wk-app .wk-reader pre{font:inherit;white-space:pre-wrap;line-height:1.85;max-width:75ch;margin:16px auto;overflow-wrap:anywhere}
      .wk-reader h3{margin:16px 0}
      .wekbgo-settings{width:100%;max-width:800px;padding:8px 4px 16px}
      .wekbgo-settings input:not([type=checkbox]),.wekbgo-settings select{width:100%;min-height:36px}
      .wekbgo-settings .wk-url-format{display:block;overflow-wrap:anywhere;margin-bottom:6px}
      @container (width>=460px){.wekbgo-settings .wk-url-format{margin-left:calc(35% + 10px)}}
      .wekbgo-settings fieldset{min-width:0;border:0;padding:18px 0;margin:0;border-top:1px solid var(--app-divider)}
      .wekbgo-settings legend{font-weight:600;font-size:16px;padding-right:12px;color:var(--app-brand-ink)}
      .wekbgo-settings fieldset label:not(.kb-row){display:grid;grid-template-columns:minmax(130px,35%) minmax(0,1fr);gap:10px;align-items:center;padding:6px 0}
      .wekbgo-settings:not(.wk-standalone) :is(.kb-results,pre){max-height:340px;overflow:auto}
      .wk-standalone{display:grid;grid-template-columns:156px minmax(0,1fr);gap:16px;padding:16px 0 0}
      .wk-standalone fieldset{min-height:290px;border:0;padding:10px 0}
      .wk-standalone nav{background:var(--app-page);border-radius:6px;padding:8px}
      .wk-standalone nav button{width:100%;justify-content:flex-start;min-height:38px;padding-inline:12px;font-size:14px}
      .wk-standalone footer{grid-column:1/-1}
      @container (width<660px){.wk-content{padding:16px}.wk-standalone{display:block}.wk-standalone nav{display:flex;flex-wrap:wrap;margin-bottom:12px}.wk-standalone nav button{width:auto}.wk-app .wk-search{width:100%}}
      @container (width<460px){.wekbgo-settings fieldset label:not(.kb-row){grid-template-columns:minmax(0,1fr)}.wk-app .wk-segments button{padding:4px 6px}.wk-app input:not([type=checkbox]){font-size:16px}.wk-app dialog{padding:14px}.wk-app .wk-tools{gap:4px}}
    `
    return {
      inject: ['slots', 'configForms'],
      apply(ctx) {
        ctx.slots.inject('conversation.input.left', () => ctx.slots.register({
          name: 'conversation.input.left', id: panelId, order: 20, inject: sessionId => ({ sessionId }),
        }, ({ sessionId }) => sessionId && h(ChatLibraries, { key: sessionId, sessionId, store: ctx.configForms.get(panelId) })))
        ctx.slots.inject('sidebar.panellist', () => ctx.slots.register({
          name: 'sidebar.panellist', id: panelId, order: 25, label: () => 'WeKBGo 知识库',
        }, ({ size }) => icon('Library', size)))
        ctx.slots.inject('main', () => ctx.slots.register({ name: 'main', key: panelId },
          () => h(Workspace, { ctx, store: ctx.configForms.get(panelId) })))
        ctx.slots.inject('plugins.row.config', () => ctx.slots.register({
          name: 'plugins.row.config', key: 'wekbgo-harness#wekbgo-harness', locale: 'wekbgo-harness',
        }, ({ view, form }) => view === 'summary' ? 'WeKBGo-Harness' : h(Settings, { form, ctx })))
      },
    }
  },
  meta: () => ({ stylesheets: {} }),
})
