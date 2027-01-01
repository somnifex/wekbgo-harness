    function Manager({ settingsRevision, openRecognitionSettings, compatible, full, root, name, imports, taskView, pageSize = 50 }) {
      const [tab, setTab] = useState('文档')
      const [pageReport, setPageReport] = useState({id:'',open:false,count:50})
      const [grid, setGrid] = useState(false)
      const [folder, setFolder] = useState('')
      const [tag, setTag] = useState('')
      const [mode, setMode] = useState('hybrid')
      const [sort, setSort] = useState('')
      const [types, setTypes] = useState([])
      const [tags, setTags] = useState([])
      const [statusFilter, filterState] = useState('')
      const [facets, setFacets] = useState({})
      const [collapsed, collapse] = useState([])
      const [closingNote, askClose] = useState(false)
      const [disk, showDisk] = useState(null)
      const [draftStatus, draftMessage] = useState('')
      const [recent, setRecent] = useState([])
      const [historyFilter, filterHistory] = useState('')
      const [historyState, filterHistoryState] = useState('')
      const [querying, searching] = useState(false)
      const pendingSearch = useRef()
      const draft = useRef()
      const anchor = useRef()
      const manager = useRef()
      const [editor, edit] = useState(null)
      const dirtyNote = editor && JSON.stringify(editor) !== JSON.stringify(draft.current?.base)
      async function openEditor(base) {
        const path = base.expectedHash ? base.path : ''
        const saved = await request('draft', { path, mode: 'get' })
        draft.current = { path, base, version: saved.version, writes: Promise.resolve() }
        askClose(false); showDisk(null); draftMessage(''); report('')
        if (saved.value) {
          if (saved.value.expectedHash !== base.expectedHash) { showDisk(base); draftMessage('原文已更新，请核对两份内容后再保存。') }
          else draftMessage('已恢复上次草稿')
        }
        edit(saved.value || base)
      }
      function writeDraft(value) {
        const entry = draft.current
        clearTimeout(entry.timer)
        const save = async () => {
          if (!value && !entry.version) return
          const result = await request('draft', { mode: value ? 'put' : 'remove', path: entry.path, version: entry.version, value })
          entry.version = result.version
        }
        entry.writes = entry.writes.catch(() => {}).then(save)
        return entry.writes
      }
      async function leaveNote(keep) {
        try {
          await writeDraft(keep ? editor : null)
          askClose(false); edit(null); report(keep ? '草稿已保留，下次打开时恢复' : '')
        } catch (error) { draftMessage(error.message || '草稿操作失败，内容仍在编辑器中') }
      }
      useEffect(() => {
        if (!editor) return
        const entry = draft.current
        entry.timer = setTimeout(() => {
          if (draft.current !== entry) return
          writeDraft(dirtyNote ? editor : null).then(() => {
            if (draft.current === entry) draftMessage(dirtyNote ? '已自动保存到本地草稿' : '')
          }).catch(() => draftMessage('草稿保存失败，请先保存笔记或复制内容'))
        }, 350)
        const protect = e => { if (dirtyNote) { e.preventDefault(); e.returnValue = '' } }
        window.addEventListener('beforeunload', protect)
        return () => { clearTimeout(entry.timer); window.removeEventListener('beforeunload', protect) }
      }, [editor])
      function remember() {
        const el = document.activeElement
        const panel = manager.current?.closest('.wk-panel')
        const buttons = Array.from(manager.current?.querySelectorAll('button,select') || [])
        anchor.current = { path: el?.closest('[data-path]')?.dataset.path, top: panel?.scrollTop, index: buttons.indexOf(el), label: el?.getAttribute('aria-label'), text: el?.textContent }
      }
      function back() {
        if (selected?.galleryOrigin) return select(selected.galleryOrigin)
        select(null)
        const from = anchor.current
        if (!from) return
        requestAnimationFrame(() => {
          const panel = manager.current?.closest('.wk-panel')
          if (panel) panel.scrollTop = from.top || 0
          const buttons = Array.from(manager.current?.querySelectorAll('button,select') || [])
          const el = buttons.find(b => (!from.path || b.closest('[data-path]')?.dataset.path === from.path) && (from.label ? b.getAttribute('aria-label') === from.label : b.textContent === from.text || from.text === '开始复核' && b.textContent === '继续复核')) || buttons[from.index]
          el?.focus({ preventScroll: true }); el?.scrollIntoView({ block: 'nearest' })
        })
      }
      const [batch, setBatch] = useState(null)
      const [picked, setPicked] = useState([])
      const [actions, setActions] = useState({})
      const [bin, setBin] = useState([])
      const [jobDetail, inspectJob] = useState(null)
      const [menu, setMenu] = useState(null)
      const menuRef = useRef()
      useEffect(() => {
        if (!menu) return
        const el = menuRef.current
        const close = e => {
          if (e.key === 'Escape') { el?.querySelector('summary')?.focus(); setMenu(null) }
          else if (!el?.contains(e.target)) setMenu(null)
        }
        const list = el?.querySelector('.wk-menu')
        if (list && list.getBoundingClientRect().bottom > (el.closest('.wk-panel')?.getBoundingClientRect().bottom || innerHeight) && el.getBoundingClientRect().top > list.offsetHeight) list.classList.add('wk-above')
        document.addEventListener('pointerdown', close, true)
        document.addEventListener('focusin', close)
        document.addEventListener('keydown', close)
        return () => {
          document.removeEventListener('pointerdown', close, true)
          document.removeEventListener('focusin', close)
          document.removeEventListener('keydown', close)
        }
      }, [menu])
      const [filters, setFilters] = useState(false)
      const [total, setTotal] = useState(0)
      const listing = useRef({})
      const lastView = useRef(null)
      const returnTo = useRef()
      const [capabilities, showCapabilities] = useState(null)
      const [instance, setInstance] = useState('')
      const [checkedRevision, setCheckedRevision] = useState(null)
      const [connectionError, setConnectionError] = useState('')
      const [search, setSearch] = useState('')
      const [items, setItems] = useState([])
      const [selected, select] = useState(null)
      useEffect(() => setMenu(null), [tab, selected, instance])
      const [job, setJob] = useState({})
      const lastJob = useRef(null)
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
      const importing = ['preparing', 'uploading', 'pending', 'parsing'].includes(phase)
      const controller = require('react').useRef()
      async function saveCorrection(args) {
        const result = await request('saveCorrection',args)
        inspectJob(null)
        setJob(previous => ({ ...result, instance, parser:previous.parser, recognition:previous.recognition, root }))
        return result
      }
      async function request(op, args = {}, consent, signal = controller.current.signal) {
        // 固定发起操作时的实例，异步摘要、分片和确认均不得跨库续用。
        if (op !== 'status' && !instance) throw new Error('知识库未就绪')
        const response = await fetch('/api/wekbgo-harness', {
          method: 'POST', headers: { 'Content-Type': 'application/json' }, signal, keepalive: op === 'importCancel',
          body: JSON.stringify({ session: instance, root, op, args, consent }),
        })
        const result = await response.json()
        signal.throwIfAborted()
        if (!response.ok) throw new ManagementError(result.error)
        // 旧后端会把最近任务的错误放在顶层。只有已确认的本库任务才能按旧格式读取。
        const legacyJob = op === 'status' && result.instance && result.root === root && result.id && result.state && typeof result.error === 'object'
        if (result.error && !legacyJob) throw new ManagementError(result.error)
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
        if (!instance || !full) return
        if (taskView?.root === root && taskView !== lastView.current) { lastView.current = taskView; select(null); navigate('任务与索引'); if (taskView.jobId) run('kb_inspect', { jobId: taskView.jobId }) }
        else if (tab === '文档') run('kb_list', { ...listing.current, limit: pageSize })
      }, [instance, pageSize, taskView])
      useEffect(() => {
        if (!instance || !full || tab !== '任务与索引') return
        const ctl = new AbortController()
        request('history', {}, undefined, ctl.signal).then(data => setRecent(data.items || [])).catch(() => {})
        return () => ctl.abort()
      }, [tab, instance, job.id, job.state, phase])
      useEffect(() => {
        if (!instance || !full || tab !== '文档' || search || selected || editor || busy || batch) return
        const key = [job.id, job.state, phase].join('|')
        if (key === lastJob.current && !importing) return
        lastJob.current = key
        const ctl = new AbortController()
        let timer
        async function refreshRows() {
          try {
            const params = { ...listing.current, limit: pageSize }
            const rows = []
            let data, summary
            do {
              data = await request('kb_list', params, undefined, ctl.signal)
              summary ||= data.facets
              rows.push(...data.items); params.cursor = data.cursor
            } while (params.cursor && rows.length < items.length)
            if (ctl.signal.aborted) return
            setItems(rows); setTotal(data.total); setFacets(summary || {}); next(data.cursor ? params : null)
            setPicked(old => rows.filter(row => old.some(x => x.path === row.path && x.revision === row.revision)))
          } catch { /* 临时断连时保留当前目录 */ }
          if (!ctl.signal.aborted && importing) timer = setTimeout(refreshRows, document.hidden ? 10000 : 2000)
        }
        refreshRows()
        return () => { ctl.abort(); clearTimeout(timer) }
      }, [job.id, job.state, phase, busy, tab, search, selected, instance, editor, batch])
      useEffect(() => {
        const poll = new AbortController()
        let timer
        async function refresh() {
          try {
            const status = await request('status', {}, undefined, poll.signal)
            if (poll.signal.aborted) return
            setConnectionError('')
            const id = status.root === root ? status.instance : ''
            setCheckedRevision(settingsRevision)
            if (instance !== id) {
              setItems([]); select(null); next(null); mark([]); showIssues([]); propose([]); pick([]); report('')
              setTab(previous => previous === '任务与索引' ? previous : '文档'); setSearch(''); setFolder(''); setTag(''); setSort(''); setTags([]); setTypes([]); filterState(''); setFacets({}); collapse([]); setPicked([]); edit(null); setBatch(null); setActions({}); setBin([]); inspectJob(null); listing.current = {}; setTotal(0); lock(false)
              setInstance(id)
            }
            if (!id) report('知识库已切换，请重新打开')
            setJob(old => JSON.stringify(old) === JSON.stringify(status) ? old : id ? status : {})
            timer = setTimeout(refresh, document.hidden ? 10000 : status.state === '进行中' || importing ? 1000 : 4000)
          } catch (err) {
            if (!poll.signal.aborted) {
              setConnectionError(err instanceof ManagementError ? err.message : '管理服务未连接')
              timer = setTimeout(refresh, 6000)
            }
          }
        }
        refresh()
        return () => { poll.abort(); clearTimeout(timer) }
      }, [job.state, instance, root, settingsRevision])
      useEffect(() => {
        if (!instance || (!full && !actions.running)) return
        const ctl = new AbortController()
        let timer
        async function poll() {
          try {
            const data = await request('documentStatus', {}, undefined, ctl.signal)
            setActions(data)
            if (data.running) timer = setTimeout(poll, 700)
          } catch { if (!ctl.signal.aborted) report('无法读取文件操作记录') }
        }
        poll()
        return () => { ctl.abort(); clearTimeout(timer) }
      }, [instance, actions.id, actions.running, tab])
      useEffect(() => {
        if (actions.id && !actions.running && tab === '文档' && !search) run('kb_list', listing.current)
        if (actions.id && !actions.running && tab === '回收站') run('trash')
      }, [actions.running, actions.id])
      useEffect(() => () => { if (selected?.url) URL.revokeObjectURL(selected.url) }, [selected?.url])
      async function original(args, signal) {
        let bytes, offset = 0, revision = args.revision
        do {
          const part = await request('original', { path: args.path, revision, offset }, undefined, signal)
          bytes ??= new Uint8Array(part.size)
          revision ??= part.revision
          if (part.size !== bytes.length || revision !== part.revision || !part.data) throw new Error('文件已变化，请重新打开')
          const chunk = Uint8Array.from(atob(part.data), c => c.charCodeAt(0))
          bytes.set(chunk, offset); offset += chunk.length
        } while (offset < bytes.length)
        const hash = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)), n => n.toString(16).padStart(2, '0')).join('')
        signal.throwIfAborted()
        if (hash !== revision) throw new Error('文件已变化，请重新打开')
        const ext = args.path.split('.').pop().toLowerCase()
        const type = ext === 'pdf' ? 'application/pdf' : 'image/' + (ext === 'jpg' ? 'jpeg' : ext)
        select({ ...args, args, revision, url: URL.createObjectURL(new Blob([bytes], { type })), pdf: ext === 'pdf' })
      }
      async function readNote(path, revision) {
        let content = '', cursor
        do {
          const page = await request('kb_read', { path, revision, cursor })
          revision ||= page.revision
          content += page.content; cursor = page.cursor
        } while (cursor)
        return { path, content, expectedHash: revision }
      }
      async function run(op, args = {}, focus) {
        if (busy || !instance) return
        if (!selected && ['review','kb_read','render','original','figures'].includes(op)) remember()
        if (op === 'kb_search') { pendingSearch.current = new AbortController(); searching(true) }
        const signal = op === 'kb_search' ? AbortSignal.any([controller.current.signal, pendingSearch.current.signal]) : controller.current.signal
        lock(true); report('')
        try {
          if (['kb_search','kb_list','kb_inspect'].includes(op)) { propose([]); pick([]) }
          if (op === 'kb_list') args = { ...args, limit: pageSize }
          if (op === 'original') return await original(args, signal)
          if (op === 'editNote') {
            await openEditor(await readNote(args.path, args.revision)); return
          }
          const data = await request(op, args, undefined, signal)
          if (op === 'components') { showCapabilities(data); return }
          if (op === 'sync') { report('更新 ' + data.indexed + ' 份 · 移除 ' + data.removed + ' 份 · 跳过 ' + (data.skipped?.length || 0) + ' 份'); return }
          if (op === 'figures') {
            select({...data, gallery:true, args})
            return
          }
          if (op === 'kb_import' || op === 'retryPDF') { inspectJob(null); select(null); setJob(data); return }
          if (op === 'documents') {
            setBatch(null); setPicked([])
            if (args.mode === 'parse') { inspectJob(null); importQueue.current.attach(data) }
            else setActions({ id: data.id, running: true })
          } else if (op === 'trash') setBin(data.items || [])
          else if (op === 'stopDocuments') report('正在停止剩余操作')
          else if (op === 'kb_save' || op === 'kb_update') {
            edit(null); askClose(false); await writeDraft(null).catch(() => report('笔记已保存，旧草稿未清除')); setSearch(''); setPicked([])
            const updated = await request('kb_list', { ...listing.current, limit: pageSize }).catch(() => null)
            if (!updated) { report((data.warning || '已保存') + '，请刷新目录'); return }
            setItems(updated.items); setTotal(updated.total); setFacets(updated.facets || {})
            next(updated.cursor ? { ...listing.current, cursor: updated.cursor } : null)
            report(data.warning || '已保存 · ' + data.path)
          } else if (op === 'kb_inspect' && args.jobId) { if (!data?.id) throw new Error('任务记录已失效'); inspectJob(data); setTab('任务与索引'); setItems([]); next(null) }
          else if (op === 'suggestions') {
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
          } else if (op === 'kb_read' || op === 'review' || op === 'render') {
            const galleryOrigin = selected?.gallery && focus ? {...selected,args:{...selected.args,focus}} : selected?.galleryOrigin
            select({ ...data, args, galleryOrigin })
          }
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
            if (!args.cursor) setPicked([])
            if (op === 'kb_list' && !args.cursor) { listing.current = { ...args, refresh: undefined }; setFacets(data.facets || {}) }
            setTotal(data.total ?? rows.length)
            mark([]); showIssues([])
            setItems(args.cursor ? items.concat(rows) : rows)
            next(data.cursor ? { ...args, refresh: undefined, cursor: data.cursor } : null)
            if (data.warning) report(data.warning)
            else if (!rows.length) report('暂无结果')
          }
        } catch (e) { if (args.cursor && op === 'kb_list') { next(null); report('目录已变化，请刷新列表'); return }
          if (op === 'kb_update' && /冲突|版本|已变化/.test(e.message)) {
            const latest = await readNote(args.path).catch(() => null)
            if (latest) showDisk(latest)
          }
          if (!signal.aborted) report(e.message?.match(/^[\u4e00-\u9fa5]/) ? e.message : '操作失败') }
        finally {
          if (op === 'kb_search') searching(false)
          if (!signal.aborted || op === 'kb_search' && !controller.current.signal.aborted) lock(false)
        }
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
      const submitFiles = (mode, rows, destination = '') => run('documents', { mode, files: rows.map(row => ({
        path: row.path, revision: row.revision || undefined, key: row.key,
        to: mode === 'restore' ? destination : mode === 'move' ? (rows.length === 1 ? destination : [destination, directoryName(row.path)].filter(Boolean).join('/')) : undefined,
      })) })
      function fileButtons(rows) {
        const disabled = busy || importing || actions.running || job.state === '进行中'
        return h('div', { className: 'kb-actions' },
          button(rows.length === 1 ? '移动或重命名' : '批量移动', () => setBatch({ rows, destination: rows.length === 1 ? rows[0].path : '' }), disabled),
          button('重新解析', () => submitFiles('parse', rows), disabled),
          button('移入回收站', () => submitFiles('trash', rows), disabled))
      }
      function resultRow(row, i) {
        const previous = items[i - 1]
        const samePage = row.snippet && previous?.snippet && previous.path === row.path && previous.page === row.page
        const picture = row.kind === 'caption'
        const fileIcon = picture ? 'Image' : /^(png|jpg|jpeg|webp|bmp|gif|tiff?)$/.test(row.type) ? 'FileImage' : /^(xlsx?|csv|ods)$/.test(row.type) ? 'FileSpreadsheet' : 'FileText'
        const source = row.path + (row.page ? ' · 第 ' + row.page + ' 页' : '')
        const snippet = row.snippet?.replace(/^#{1,6}\s+/, '')
        return h('div', { key: [row.path, row.page, row.start, i].join(':'), className: 'kb-row wk-document', 'data-state':row.state },
          full && tab === '文档' && row.type && h('input', { type: 'checkbox', 'aria-label': '选择 ' + row.path, checked: picked.includes(row), disabled: busy || picked.length >= 100 && !picked.includes(row), onChange: e => setPicked(e.target.checked ? [...picked, row] : picked.filter(item => item !== row)) }),
          (!full || tab === '收件箱') && row.path.startsWith('Inbox/') && row.revision && !row.page && h('input', { type: 'checkbox', 'aria-label': '归档 ' + row.path, checked: checked.includes(row), disabled: busy,
            onChange: e => mark(e.target.checked ? [...checked, row] : checked.filter(r => r !== row)) }),
          h('button', { type: 'button', disabled: busy, 'aria-label': snippet ? source + ' · ' + snippet : source,
            onClick: () => row.kind === 'caption' ? run('figures',{path:row.path,revision:row.revision,focus:row.attachment}) : run(['pdf','tif','tiff'].includes(row.type) && !row.snippet ? 'render' : ['jpg','jpeg','bmp','png','webp','gif'].includes(row.type) ? 'original' : 'kb_read', { path: row.path, page: row.page, revision: row.revision || undefined,
              cursor: !row.kind && row.start >= 12000 ? String(Math.max(0, row.start - 200)) : undefined }) },
            full ? h('strong', null, icon(fileIcon,18), row.title || directoryName(row.path), picture && h('em',{className:'wk-kind'},row.manual ? '人工图片描述' : 'AI 图片描述')) : !samePage && source,
            full && h('small', null, [source, row.updated && new Date(row.updated).toLocaleDateString('zh-CN'), row.tags?.join(' · ')].filter(Boolean).join(' · ')),
            snippet && h('span', null, snippet)),
          full && row.type && h('div', { className: 'wk-row-actions' },
            row.jobId ? h('button', { type:'button', disabled:busy, onClick:() => run('kb_inspect', { jobId: row.jobId }) }, statusLabel(row.state)) : statusLabel(row.state),
            h('details', { open: menu === row.path, ref: menu === row.path ? menuRef : null },
              h('summary', { 'aria-label': '操作 ' + row.path, 'aria-expanded': menu === row.path, onClick: e => { e.preventDefault(); setMenu(menu === row.path ? null : row.path) } }, icon('Ellipsis')),
              menu === row.path && h('div', { className: 'wk-menu', onClick: () => setMenu(null) },
                button('查看图片', () => run('figures',{path:row.path,revision:row.revision || undefined}),busy),
                job.parser === 'smart' && button('补充图片理解', () => run('kb_import',{path:row.path,revision:row.revision || undefined,supplement:true}),busy),
                row.type === 'md' && row.revision && button('编辑笔记', () => run('editNote', { path: row.path, revision: row.revision }), busy),
                ['pdf','jpeg','jpg','png','gif','webp','bmp'].includes(row.type) && button('预览原件', () => run('original', { path: row.path, revision: row.revision || undefined }), busy),
                ['pdf','tif','tiff'].includes(row.type) && button('预览页图', () => run('render', { path: row.path, page: 1, revision: row.revision || undefined }), busy),
                fileButtons([row])))),
          row.cellParts?.length >= 2 && h('button', { type: 'button', className: 'kb-source', disabled: busy,
            onClick: () => run('kb_read', { path: row.path, page: row.cellParts[0].page, revision: row.revision }) },
            '第 ' + row.cellParts[0].page + ' 页'))
      }
      const scope = { ...(folder.trim() && { folder: folder.trim() }), ...(tag.trim() && { tag: tag.trim() }) }
      const listParams = { folder: folder.trim() || undefined, sort, tags, types, state: statusFilter }
      const find = () => run(search.trim() ? 'kb_search' : 'kb_list', search.trim() ? { query: search.trim(), mode, ...scope } : listParams)
      const checkGroup = (label, options, keys, change) => h('details', { className: 'wk-options' }, h('summary', null, label + (keys.length ? ' · ' + keys.length : '')),
        Object.entries(options || {}).map(([key, count]) => h('label', { key }, h('input', { type: 'checkbox', checked: keys.includes(key), onChange: e => change(e.target.checked ? [...keys, key] : keys.filter(k => k !== key)) }), key + ' (' + count + ')')))
      function tree(folders) {
        const paths = Object.keys(folders)
        const parents = new Set(paths.map(key => key.slice(0, Math.max(0, key.lastIndexOf('/')))))
        const hidden = new Set(collapsed)
        const visible = key => {
          while (key.includes('/')) {
            key = key.slice(0, key.lastIndexOf('/'))
            if (hidden.has(key)) return false
          }
          return true
        }
        const collate = new Intl.Collator('zh-CN', { numeric: true })
        const compare = (a,b) => {
          const x = a.split('/'), y = b.split('/')
          for (let i = 0; i < Math.min(x.length, y.length); i++) {
            if (x[i] !== y[i]) return collate.compare(x[i], y[i]) || (x[i] < y[i] ? -1 : 1)
          }
          return x.length - y.length
        }
        return paths.filter(visible).sort(compare).map(key => h('div', { key, style: { paddingLeft: key ? Math.min(8,key.split('/').length-1)*12 : 0 } },
          key && parents.has(key) ? h('button', { type:'button', 'aria-expanded':!hidden.has(key), 'aria-label':(hidden.has(key) ? '展开 ' : '折叠 ') + key,
            onClick: () => collapse(hidden.has(key) ? collapsed.filter(path => path !== key) : [...collapsed,key]) }, icon(hidden.has(key) ? 'ChevronRight' : 'ChevronDown', 14)) : null,
          h('button', { title:key || '全部目录', type:'button', disabled:busy, 'aria-pressed':folder === key, onClick:() => chooseFolder(key) },
            icon('Folder',14), h('span', null, key ? directoryName(key) : '全部目录'), h('small', null, folders[key]))))
      }
      const chooseFolder = key => { setFolder(key); setSearch(''); run('kb_list', { ...listParams, folder: key || undefined }) }
      function navigate(name) {
        inspectJob(null); setPicked([]); setTab(name); setItems([]); setTotal(0); next(null); mark([]); showIssues([]); propose([]); pick([]); report('')
        if (name === '文档') find()
        if (name === '收件箱') run('kb_list', { folder: 'Inbox' })
        if (name === '回收站') run('trash')
        if (name === '整理') run('suggestions')
      }
      const browsing = !full || tab === '文档'
      const organizing = !full || tab === '整理'
      const tasks = !full || tab === '任务与索引'
      const blocked = busy || !instance || checkedRevision !== settingsRevision
      const configureRecognition = page => {
        returnTo.current = { instance, id:task.id, review:selected?.reviewPages && { ...selected.args, page: Number.isInteger(page) ? page : selected.page } }
        openRecognitionSettings?.()
      }
      useEffect(() => {
        const pending = returnTo.current
        if (!pending || !instance || pending.instance === instance) return
        returnTo.current = null
        if (pending.review) run('review', pending.review)
        else if (pending.id) run('kb_inspect', { jobId:pending.id })
      }, [instance])
      const task = jobDetail && jobDetail.id !== job.id ? jobDetail : job
      const taskError = task.jobError ?? task.error
      const taskReason = task.reason || (task.state === '失败' && taskError?.message)
      const timing = task.report?.timing
      const attempts = recent.find(row => row.id === task.id)?.attempts
      const turnPage = page => {
        if (!selected || !page || page > selected.pages) return null
        const image = selected.review?.includes(page)
        return action(page < (selected.page || 1) ? '上一页' : '下一页', image ? 'render' : 'kb_read', { path:selected.path, revision:selected.revision, page })
      }
      const review = task.report?.review
      const groups = Object.entries(Array.isArray(review) ? { [task.path]: review } : review || {}).filter(([,pages]) => pages.length)
      const retry = row => h('div', { className:'kb-actions' }, button(row.report?.engine === 'local' && /[.]pdf$/i.test(row.path) ? '重试未完成和待复核页' : '重试此文件', () => submitFiles('parse', [row]), blocked || importing || job.state === '进行中'),
        ['local','dsh-vlm'].includes(row.report?.engine) && /[.]pdf$/i.test(row.path) && button('重新解析全部页面', () => run('retryPDF', { id: row.id, path: row.path }), blocked || importing || job.state === '进行中'))
      const importer = h('div', { className: 'kb-actions wk-importer' },
        full && button('新建笔记', () => openEditor({ path: (folder || 'Inbox') + '/新笔记.md', content: '', tags: '' }).catch(() => report('无法读取本地草稿，请重新打开知识库')), blocked),
        h('input', { ref: filePicker, hidden: true, type: 'file', multiple: true, 'aria-label': '选择导入文件', onChange: e => { const files = Array.from(e.target.files); e.target.value = ''; chooseFiles(files) } }),
        h('input', { ref: folderPicker, hidden: true, type: 'file', multiple: true, webkitdirectory: '', 'aria-label': '选择导入文件夹', onChange: e => { const files = Array.from(e.target.files); e.target.value = ''; chooseFiles(files) } }),
        h('button', { type: 'button', className: full && tasks && (groups.length || task.report?.figureIssues) ? '' : 'wk-primary', onClick: () => filePicker.current.click(), disabled: blocked || importing || job.state === '进行中' }, icon('Upload'), '导入文件'),
        button('导入文件夹', () => folderPicker.current.click(), blocked || importing || job.state === '进行中'))
      return h('section', { className: 'kb-manager', ref: manager, onDragOver: event => event.preventDefault(), onDrop: dropFiles },
        capabilities && h(Modal, { title:'文档识别能力', close: () => showCapabilities(null) },
          h(CapabilityList, { info:capabilities }), h('footer', null, button('关闭', () => showCapabilities(null)),
            button('文字识别设置', () => { showCapabilities(null); configureRecognition() }))),
        selected?.gallery ? h(GalleryBoundary,{back,key:selected.path},h(FigureGallery,{item:selected,request,run,back,busy,saveCorrection,select})) : selected?.image ? h(PageReader, { saveCorrection, key:[selected.path, selected.revision, selected.args.id, selected.page].join('|'), openRecognitionSettings:page => configureRecognition(page), item:selected, run, request, busy, back, report }) : selected ? h('div', { className: 'wk-reader' },
          h('header', { className: 'wk-bar' }, button('返回', back, busy), h('strong', null, selected.path, selected.page && ' · 第 ' + selected.page + ' 页')),
          selected.continuationReview && h('output', null, selected.continuationReview),
          selected.url ? (selected.pdf ? h('iframe', { title: 'PDF 原件预览', src: selected.url, style: { width: '100%', height: '65vh', border: 0 } }) : h('img', { src: selected.url, alt: selected.path, onError: () => report('无法解码图片，请用本地阅读器打开'), style: { maxWidth: '100%' } })) : h('pre', { key: selected.args.cursor }, selected.content),
          h('div', { className: 'kb-actions' },
            selected.url && !selected.pdf && action('识别文字','kb_read',{path:selected.path,revision:selected.revision,page:1}),
            selected.path.toLowerCase().endsWith('.pdf') && !selected.url && action('预览原件', 'original', { path: selected.path, revision: selected.revision }),
            selected.pages > 1 && turnPage((selected.page || 1) - 1),
            selected.pages > 1 && turnPage((selected.page || 1) + 1),
            selected.pages > 1 && !selected.page && /[.](pdf|tiff?)$/i.test(selected.path) && action('从第一页阅读', 'render', { path:selected.path, revision:selected.revision, page:1 }),
            Number(selected.args.cursor) > 0 && action('上一段', 'kb_read', { ...selected.args, revision: selected.revision, cursor: String(Math.max(0, Number(selected.args.cursor) - 12000)) }),
            selected.cursor && action('下一段', 'kb_read', { ...selected.args, revision: selected.revision, cursor: selected.cursor }))) : [
          editor && h(Modal, { key: 'note', title: editor.expectedHash ? '编辑笔记' : '新建笔记', close: () => dirtyNote ? askClose(!closingNote) : leaveNote(false), busy },
            h('div', { className: 'wk-editor' },
              h('label', null, '库内路径', h('input', { value: editor.path, disabled: busy || !!editor.expectedHash, onChange: e => edit({ ...editor, path: e.target.value }) })),
              !editor.expectedHash && h('label', null, '标签（逗号分隔）', h('input', { value: editor.tags, onChange: e => edit({ ...editor, tags: e.target.value }) })),
              h('label', null, 'Markdown 原文', h('textarea', { rows: 14, value: editor.content, disabled: busy, onChange: e => edit({ ...editor, content: e.target.value }) })),
              disk && h('section', {className:'wk-prompt'}, h('strong', null, '磁盘上的最新版本'),
                h('textarea', { rows:5, readOnly:true, 'aria-label':'磁盘上的最新版本', value:disk.content }),
                button('已核对，以最新版本为基础继续编辑', () => { draft.current.base = disk; edit({ ...editor, expectedHash:disk.expectedHash }); showDisk(null); report(''); draftMessage('保存时将再次检查版本') }, busy)),
              draftStatus && h('small', {role:'status'}, draftStatus),
              closingNote && h('section', { className:'wk-prompt', role:'alert' }, h('strong', null, '当前笔记尚未保存'),
                h('div',{className:'kb-actions'},button('继续编辑', () => askClose(false)), button('保留草稿', () => leaveNote(true)), button('放弃修改', () => leaveNote(false)))),
              message && h('output', null, message), h('footer', null, button('保存笔记', () => editor.expectedHash ? run('kb_update', { ...editor, mode: 'replace' }) : run('kb_save', { ...editor, tags: editor.tags.split(/[,，]/).map(x => x.trim()).filter(Boolean) }), busy || !!disk || !editor.content.trim() || !editor.path.toLowerCase().endsWith('.md'))))),
          batch && h(Modal, { key: 'move', title: '移动或重命名', close: () => setBatch(null), busy }, h('div', { className: 'wk-editor' },
            h('label', null, batch.rows.length === 1 ? '目标相对路径（保留扩展名）' : '目标目录（留空为根目录）', h('input', { value: batch.destination, onChange: e => setBatch({ ...batch, destination: e.target.value }) })),
            message && h('output', null, message), button('预览移动', () => submitFiles('move', batch.rows, batch.destination.trim()), busy))),
          full && browsing && job.parser === 'auto' && h('div', { className:'wk-recognition-info', key:'legacy' }, '本库沿用旧版本机解析。可启用智能解析，按需识别扫描件和图片。', button('文字识别设置', openRecognitionSettings, blocked)),
          full && h('div', { className: 'wk-bar wk-filter wk-tabs', key: 'tabs' }, h('div', { className: 'wk-segments' },
            ['文档','收件箱','整理','任务与索引','回收站'].map(name => h('button', { type: 'button', key: name, disabled: blocked,
              'aria-pressed': tab === name, onClick: () => navigate(name) }, icon({文档:'Files',收件箱:'Inbox',整理:'Layers',任务与索引:'ListChecks',回收站:'Trash2'}[name]), name, name === '任务与索引' && job.state === '进行中' && ' · 进行中'))), importer),
          browsing && job.state === '进行中' && h('div',{key:'active-job',className:'wk-active-job',role:'status'}, icon('ScanText'), h('span',null,job.stage, ' · ',directoryName(job.path || ''), job.total ? ' · ' + job.done + ' / ' + job.total : ''), button('查看任务',()=>navigate('任务与索引'))),
          browsing && h('div', { className: 'kb-actions wk-query', key: 'search' },
            h('label',{className:'wk-search'},icon('Search'),h('input', { type: 'search', value: search, 'aria-label': '检索知识库', placeholder: '检索知识库', onChange: e => setSearch(e.target.value), onKeyDown: e => {
              if (e.key === 'Enter') { e.preventDefault(); if (!e.nativeEvent.isComposing && e.keyCode !== 229) find() }
            } })), querying ? button('取消检索', () => { pendingSearch.current.abort(); report('已取消检索') }) : button(search.trim() ? '检索' : '目录', find, blocked),
            full && tool('RefreshCw', '刷新目录', () => { setSearch(''); run('kb_list', { ...listParams, refresh: true }) }, blocked),
            full && tool('SlidersHorizontal', '筛选', () => setFilters(!filters), blocked, filters),
            full && !search.trim() && h('select', { 'aria-label': '资料排序', value: sort, disabled: blocked, onChange: e => {
              setSort(e.target.value); run('kb_list', { ...listParams, sort: e.target.value })
            } }, h('option', { value: '' }, '按路径'), h('option', { value: 'recent' }, '最近更新'), h('option',{ value: 'oldest' }, '最早更新'), h('option',{ value: 'name' }, '名称升序'), h('option',{ value: 'reverse' }, '名称降序')),
            full && h('div', { className: 'wk-segments' }, tool('List','列表', () => setGrid(false), false, !grid), tool('LayoutGrid','网格', () => setGrid(true), false, grid))),
          full && browsing && filters && h('div', { className: 'kb-actions wk-filters', key: 'filters' },
            h('input', { value: folder, 'aria-label': '相对目录', placeholder: '相对目录', onChange: e => setFolder(e.target.value) }),
            !search.trim() && checkGroup('标签（全部匹配）', facets.tags, tags, setTags),
            !search.trim() && checkGroup('文件类型', facets.types, types, setTypes),
            !search.trim() && h('select', { 'aria-label': '处理状态', value: statusFilter, onChange: e => filterState(e.target.value) }, ['', '未索引', '已索引', '等待解析', '进行中', '待复核', '已完成', '已取消', '已中断', '失败', '不可读'].map(k => h('option',{key:k,value:k}, k || '全部状态'))),
            search.trim() && h('input', { value: tag, 'aria-label': '标签', placeholder: '标签', onChange: e => setTag(e.target.value) }),
            h('select', { 'aria-label': '检索方式', value: mode, onChange: e => setMode(e.target.value) }, h('option', { value: 'hybrid' }, '混合检索'), h('option', { value: 'keyword' }, '关键词检索')),
            button('应用', find, blocked), button('重置', () => { setFolder(''); setTag(''); setMode('hybrid'); setSearch(''); setSort(''); filterState(''); setTypes([]); setTags([]); run('kb_list') }, blocked)),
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
          full && instance && (browsing || tab === '收件箱') && h('small', { key: 'count' }, '共 ' + total + ' 条'),
          full && browsing && items.some(row => row.type) && h('div', { className: 'kb-actions wk-pick', key: 'pick' },
            button(picked.length ? '取消选择' : '选择已加载项（最多 100）', () => setPicked(picked.length ? [] : items.slice(0,100)), blocked),
            picked.length > 0 && h('small', null, '已选 ' + picked.length), picked.length > 0 && fileButtons(picked)),
          tab === '回收站' && h('div', { key: 'bin' }, bin.length === 0 && h('small', null, '回收站为空'), bin.map(row => h(TrashRow, { key: row.key, row, submit: submitFiles, request, blocked }))),
          actions.id && (tasks || actions.running || tab === '回收站') && h('details', { key: 'actions', open: true }, h('summary', null, actions.label || '文件操作', actions.running ? ' · 进行中' : ' · 操作结果'),
            actions.running && action('停止剩余操作','stopDocuments',{id: actions.id}), actions.warning,
            actions.rows?.map(row => h('p', { key: row.path }, row.path, ' ', statusLabel(row.state)))),
          h('div', { key: 'items', className: 'wk-browser' },
            full && browsing && !search && Object.keys(facets.folders || {}).length > 1 && h('aside', { className: 'wk-tree', 'aria-label': '目录树' },
              tree(facets.folders)),
            h('div', { className: 'kb-results' + (grid && browsing ? ' wk-grid' : '') }, items.map(resultRow), cursor && action('更多', 'kb_list', cursor))),
          tasks && h(RecognitionSummary, { info:job.recognition, parser:job.parser }),
          tasks && task.id && h('div', { key: 'progress', className: 'kb-job' },
            task.id !== job.id && button('返回当前任务', () => inspectJob(null)),
            !groups.length && task.path && h('strong', null, task.path),
            h('div', { role: 'status' }, statusLabel(task.method === 'kb_reindex' ? '重建索引 · ' + task.state : task.state, task.state), ' ',
              [task.reviewJobId && task.scope, task.reviewJobId && Number.isInteger(task.report?.indexedPages) && '可检索 '+task.report.indexedPages+' 页', task.state === '进行中' && task.stage, task.state === '进行中' && task.total && task.done + ' / ' + task.total,
              task.started && new Date(task.started).toLocaleString('zh-CN'), task.persistence === '保存失败' && task.persistence, task.ended && Math.round((task.ended-task.started)/1000) + ' 秒',
              task.model && '任务选定模型 ' + task.model, task.calls && '调用 ' + task.calls + ' 次', task.usage?.inputReports && '输入 ' + task.usage.inputTokens + ' 词元' + (task.usage.inputReports < task.calls ? '（部分）' : ''),
              task.outputTokens && (task.usage?.outputReports === task.calls ? '输出 ' : '已上报输出 ') + task.outputTokens + ' 词元', task.cached && '复用 ' + task.cached + ' 项', task.report?.figures && '插图 ' + task.report.figures + ' 张 · 待处理 ' + task.report.figureIssues + ' 张',
              task.embeddings && '向量化 ' + task.embeddings + ' 段', task.reused && '复用 ' + task.reused + ' 段',
              taskReason && [task.stage || taskError?.stage, taskReason].filter(Boolean).join(' · '), taskReason && task.lastPage && '上次处理至第 ' + task.lastPage + ' 页', task.warning].filter(Boolean).join(' · ')),
            task.requests && h('div',{className:'wk-request-status'}, '并发 ' + task.requests.active + ' / ' + task.requests.limit, ' · 等待 ' + task.requests.waiting, ' · 峰值 ' + task.requests.peak, ' · 重试 ' + task.requests.retries, task.thinking && ' · 思考 ' + ({off:'关闭',none:'关闭',minimal:'最低',low:'低',follow:'跟随模型',unsupported:'未声明'}[task.thinking] || task.thinking)),
            task.state === '进行中' && h('progress', task.total ? { value: task.done, max: task.total } : {}),
            (timing || task.report?.pages || attempts?.length > 0) && h('details', {open:pageReport.id === task.id && pageReport.open,onToggle:e=>{const open=e.currentTarget.open;setPageReport(old=>old.id === task.id && old.open === open ? old : {id:task.id,open,count:50})}}, h('summary', null, '处理详情与历史尝试'),
              h('p',null, [task.scope, task.persistence, task.report?.pages && '共 ' + task.report.pages + ' 页', Number.isInteger(task.report?.indexedPages) && '可检索 ' + task.report.indexedPages + ' 页'].filter(Boolean).join(' · ')),
              timing && h('small',null,'排队 ' + task.queuedMs + ' · 读取 ' + timing.read + ' · 解析与保存 ' + timing.parse + '（扫描页含 OCR ' + (task.scanMs || 0) + '，断点写入 ' + (task.writeMs || 0) + '） · 索引 ' + timing.index + ' 毫秒'),
              attempts?.map((id, index) => h('button', {type:'button', key:id, disabled:blocked, onClick:()=>run('kb_inspect',{jobId:id})}, '查看前 ' + (index + 1) + ' 次的记录')),
              pageReport.id === task.id && pageReport.open && task.report?.pages && h('ul', null, Array.from({length:Math.min(task.report.pages,pageReport.count)}, (_,i) => h('li', {key:i},'第 ' + (i+1) + ' 页 · ' + [task.report.sources?.[i+1], task.report.issues?.[i+1] || (task.report.indexedPages != null ? '已索引' : '已处理')].filter(Boolean).join(' · ')))),
              pageReport.open && task.report?.pages > pageReport.count && button('加载更多页',()=>setPageReport({...pageReport,count:pageReport.count+50}))),
            (groups.length > 0 || task.report?.figureIssues > 0 || Object.keys(task.report?.figureReview || {}).length > 0) && h('h3', null, icon('ListChecks',17), '复核清单'),
            groups.map(([path,pages]) => h(ReviewSummary, { key: task.id + path, task, path, pages, request, run, retry, blocked })),
            task.report?.figureIssues > 0 && h('section',{className:'wk-review-summary'},
              h('strong',null,icon('Images',17),'图片描述'), h('div',{className:'wk-counts'},'待处理 ' + task.report.figureIssues + ' 张'),
              h('div',{className:'kb-actions'},h('button',{type:'button',className:'wk-primary',onClick:()=>run('figures',{path:task.path,revision:task.revision,unresolved:true}),disabled:blocked},'查看待处理图片'))),
            Object.entries(task.report?.figureReview || {}).map(([page,reason]) => h('div', { key:'figure-review-'+page, className:'kb-actions' },
              h('span', null, '第 ' + page + ' 页 · ' + reason),
              button('查看原页', () => run('render', {path:task.path,revision:task.revision,page:Number(page)}), blocked))),
            !groups.length && task.method === 'kb_import' && taskError?.retryable !== false && task.state !== '进行中' && retry(task)),
          tasks && h('div', { className: 'kb-actions wk-toolbar', key: 'job' },
            job.state === '进行中' ? action('取消任务', 'cancel', { id: job.id }) : [action('更新变更索引','sync'), action('重建索引', 'kb_reindex')],
            action('检测向量模型','kb_inspect',{probe:'embedding'}), action('检查文字识别能力','components'), button('文字识别设置', configureRecognition, blocked)),
          tasks && full && h('section', { key: 'history', className:'wk-history' }, h('h3',null,'最近导入'),
            h('div',{className:'kb-actions'},h('input',{type:'search', 'aria-label':'筛选任务', placeholder:'按文件名查找', value:historyFilter,onChange:e=>filterHistory(e.target.value)}),
              h('select',{'aria-label':'任务状态',value:historyState,onChange:e=>filterHistoryState(e.target.value)},
                ['','待复核','失败','已中断','已取消','已完成'].map(v=>h('option',{key:v,value:v},v||'全部状态')))),
            !recent.length && h('small',null,'暂无导入记录'),
            recent.filter(row => (!historyState || row.state===historyState) && row.path.toLowerCase().includes(historyFilter.toLowerCase()))
              .sort((a,b) => Number(a.state==='已完成')-Number(b.state==='已完成')).map(row=>h('button', {key:row.id, type:'button', disabled:blocked, onClick:()=>run('kb_inspect',{jobId:row.id})},
                h('span',null,row.path),h('small',null,statusLabel(row.state), row.pages && ' · 共 ' + row.pages + ' 页')))),
          tasks && compatible && h('div', { className: 'kb-actions', key: 'test' }, h('select', { value: probe, 'aria-label': '检测内容', onChange: e => setProbe(e.target.value) },
            Object.entries({ basic: '版面与文字', full: '全部', image: '图像', table: '表格', formula: '公式' }).map(([k,v]) => h('option',{key:k,value:k},v))), action('检测 MinerU','kb_inspect',{probe})),
        ], h('output', null, connectionError || (busy ? '处理中' : message)))
    }
