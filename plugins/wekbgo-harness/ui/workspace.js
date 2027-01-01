    function Workspace({ ctx, store }) {
      const imports = useImports()
      const state = useSyncExternalStore(useRef(fn => store.subscribe(fn)).current, () => store.getSnapshot())
      const [opened, open] = useState(null)
      const [overview, summarize] = useState([])
      const [center, showCenter] = useState(false)
      const [taskQuery, findTask] = useState('')
      const [taskFilter, filterTasks] = useState('')
      const [taskView, openTasks] = useState(null)
      useEffect(() => {
        const ctl = new AbortController()
        let timer
        async function update() {
          try { summarize((await settingsRequest('overview', {}, ctl.signal)).rows || []) } catch { /* 下次刷新重试 */ }
          if (!ctl.signal.aborted) timer = setTimeout(update, center ? 1000 : 2500)
        }
        update()
        return () => { ctl.abort(); clearTimeout(timer) }
      }, [opened, center, state.revision])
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
        openTasks(null)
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
        const stats = overview.find(item => item.root === row.root)?.stats
        return h('article', { key: row.root, className: 'wk-card' },
          h('button', { className: 'wk-link', type: 'button', disabled: busy, onClick: () => enter(row), 'aria-label': '打开 ' + row.name, title: row.root },
            h('span', { className:'wk-folder' }, icon('Folder', 20)), h('strong', null, row.name),
            h('span', { className: 'wk-summary', title: row.description || row.root }, row.description || row.root),
            h('small', null, icon('Database', 15), stats ? h('span', null, h('b', null, stats.count), ' 份文档') : '本地知识库',
              stats?.updated ? h('time', null, '更新于 ' + new Date(stats.updated).toLocaleDateString('zh-CN')) :
                !stats && !!row.opened && h('time', null, new Date(row.opened).toLocaleDateString('zh-CN')))),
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
          onClick: () => fold({ ...folded, [label]: !collapsed }), disabled: !!keyword }, icon(label === '置顶' ? 'Pin' : 'Layers'), label, h('small', null, rows.length), icon(collapsed ? 'ChevronRight' : 'ChevronDown', 14)),
          !collapsed && h('div', { className: 'wk-shelf' }, rows.map(card)))
      }
      const activeCount = overview.filter(row => ['进行中','后台解析','正在上传','正在整理文件'].includes(row.state)).length
      const gear = h('div', { className: 'wk-tools wk-toolbar' },
        h('button',{type:'button',onClick:()=>showCenter(true)},icon('ListChecks'), '任务中心' + (activeCount ? ' · ' + activeCount : '')),
        tool('Settings', '知识库设置', () => configure({ scopeRoot:opened && current ? current.root : '', section:'基本信息' }), busy))
      return h('div', { className: 'wk-app wk-panel' }, h('style', null, css),
        h('div', { className: 'wk-content' },
          imports.panels(libraries, (root, jobId) => { open(root); openTasks({ root, jobId }) }),
          opened && current ? h('div', null,
            h('header', { className: 'wk-bar' }, h('div', { className: 'wk-crumb' },
              h('button', { type: 'button', onClick: () => open(null) }, icon('Library', 20), '知识库'), icon('ChevronRight'), h('h2', null, current.name)), gear),
            h('p', { className: 'wk-muted wk-path',title:current.root }, current.root),
            h(Manager, { settingsRevision:revision, openRecognitionSettings: () => configure({ scopeRoot:current.root, section:'文档解析' }), key: current.root, root: current.root, name: current.name, imports, taskView, pageSize: value.listPageSize, full: true, compatible: value.parser === 'mineru' && value.mineruMode === 'compatible' })) :
          h('div', null,
            h('header', { className: 'wk-bar' }, h('h1', null, icon('Library', 24), '知识库'),
              h('div', { className: 'wk-tools' }, gear,
                h('button', { className: 'wk-primary', type: 'button', disabled, onClick: () => editor(null) }, icon('FolderPlus'), '新建知识库'))),
            h('div', { className: 'wk-bar wk-filter wk-directory-filter' },
              h('div', { className: 'wk-segments' }, Object.entries(groups).map(([name, rows]) => h('button', { type: 'button', key: name,
                'aria-pressed': scope === name, onClick: () => filter(name) }, name, h('small', null, rows.length)))),
              h('div', { className: 'wk-tools' },
                h('label', { className: 'wk-search' }, icon('Search'), h('input', { type: 'search', placeholder: '搜索', 'aria-label': '搜索知识库', value: query, onChange: e => search(e.target.value) })),
                h('select', { 'aria-label': '排序', value: order, onChange: e => sort(e.target.value) }, ['最近访问','名称'].map(v => h('option', { key: v, value: v }, '排序 · ' + v))))),
            !edit && error && h('output', { role: 'alert' }, error),
            h('div', { className: 'wk-groups' }, section('置顶', shown.filter(item => item.pinned)), section('我的知识库', shown.filter(item => !item.pinned))),
            !shown.length && h('div', { className: 'wk-empty' }, icon('Search', 24), keyword ? '未找到匹配的知识库' : scope === '全部' ? '暂无知识库' : '暂无' + scope + '知识库',
              (keyword || scope !== '全部') && button('查看全部', () => { filter('全部'); search('') })),
            edit && h(LibraryEditor, { ctx, row: edit.row, close, busy, error, save })),
          center && h(Modal, { title: '任务中心', close: () => showCenter(false) },
            h('div', { className: 'kb-actions wk-query' },
              h('label', { className:'wk-search' }, icon('Search'), h('input',{ type:'search', placeholder:'按知识库或文件名筛选', 'aria-label':'查找知识库任务', value:taskQuery, onChange:e=>findTask(e.target.value) })),
              h('select', { 'aria-label':'按任务状态筛选知识库', value: taskFilter, onChange: e => filterTasks(e.target.value) },
                ['','进行中','待处理','失败','已完成'].map(v => h('option', {key:v,value:v}, v || '全部状态')))),
            libraries.filter(row => {
              const state = overview.find(item => item.root === row.root)?.state
              const group = ['进行中','后台解析','正在上传','正在整理文件'].includes(state) ? '进行中' : ['已取消','已中断','待复核'].includes(state) ? '待处理' : state
              return !taskFilter || group === taskFilter
            }).filter(row => [row.name,overview.find(x=>x.root===row.root)?.path].join(' ').toLowerCase().includes(taskQuery.toLowerCase())).map(row => {
              const item = overview.find(item => item.root === row.root)
              return h('div', { key: row.root, className: 'wk-library wk-task' }, icon('Folder'), h('div', null, h('strong', null, row.name),
                item?.path && h('small', { title:item.path }, item.path)), statusLabel(item?.state || '暂无活动'),
                h('small', null, item?.total ? item.done + ' / ' + item.total : ''),
                button('查看任务', () => { showCenter(false); open(row.root); openTasks({ root: row.root }) }))
            })),
          settings && h(Modal, { title: '知识库设置', busy: saving, close: () => {
            if (!dirty || window.confirm('放弃尚未保存的设置？')) { configure(false); setDirty(false) }
          } }, h(Settings, { ctx, form, initial:settings, standalone: true, onDirty: setDirty, onSaving: setSaving, sharedImports: imports }))))
    }
