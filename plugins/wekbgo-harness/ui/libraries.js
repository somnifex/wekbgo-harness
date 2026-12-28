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
