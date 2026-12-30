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
      function panels(rows, inspect) {
        const live = Array.from(entries.current.values()).filter(item => rows.some(row => row.root === item.root) && item.state.phase !== 'idle')
        return live.length > 0 && h('aside', { className: 'wk-dock' }, live.map(item => h(ImportPanel, { key: item.instance, item, inspect })))
      }
      return { connect, panels, phase: root => entries.current.get(root)?.state.phase }
    }
    const importLabels = { waiting: '等待导入', uploading: '上传中', queued: '等待解析', running: '解析中', done: '已完成',
      review: '待复核', existing: '已存在', skipped: '已跳过', retained: '已保留原件', failed: '失败', interrupted: '已中断', cancelled: '已取消' }
    function ImportPanel({ item, inspect }) {
      const { queue, state, name } = item
      const { phase, rows } = state
      const [page, turn] = useState(0)
      const [filter, choose] = useState('全部')
      const [folded, fold] = useState(true)
      const [error, warn] = useState('')
      useEffect(() => {
        if (!['parsing','pending','done'].includes(phase)) return
        let timer, stopped = false
        async function refresh() {
          try { await queue.refresh(); warn('') }
          catch (err) { warn(err.message) }
          if (!stopped) timer = setTimeout(refresh, document.hidden ? 10000 : phase === 'done' ? 5000 : 1200)
        }
        refresh()
        return () => { stopped = true; clearTimeout(timer) }
      }, [phase, queue])
      useEffect(() => { if (phase === 'ready' || phase === 'uploading') { choose('全部'); turn(0); fold(true) } }, [phase])
      if (phase === 'preparing') return h('div', { className: 'wk-import', role: 'status' }, '正在检查文件')
      if (state.recognition) {
        const { path, summary, canRemember } = state.recognition
        const decide = choice => queue.decide(choice).catch(err => warn(err.message))
        return h(Modal, { title: '确认图文解析', className: 'wk-import wk-preview', close: () => decide('skip') },
          h('strong', null, name + ' · ' + path), summary.map((line,i) => h('p', { key: i }, line)),
          h('small', null, '图片和关联文字可能包含敏感信息，模型服务可能收费。记住后仅限本库、当前模型和识别范围，可在文档解析中撤销。'),
          error && h('p', { role:'alert' }, error), h('footer', null,
            button('仅保存原件', () => decide('skip')), canRemember && button('允许并记住', () => decide('remember')),
            h('button', { type:'button', className:'wk-primary', onClick: () => decide('once') }, '仅允许本次')))
      }
      const ready = phase === 'ready', done = phase === 'done', uploading = phase === 'uploading'
      const counts = Object.fromEntries(Object.keys(importLabels).map(key => [key, 0]))
      for (const row of rows) counts[row.state]++
      const summary = '共 ' + rows.length + ' 项 · ' + Object.entries(importLabels).filter(([key]) => counts[key]).map(([key, label]) => label + ' ' + counts[key]).join(' · ')
      const retryable = row => row.error?.retryable !== false && (row.saved || row.canUpload) && (['retained','failed','interrupted','cancelled','review'].includes(row.state) || row.saved && row.state === 'waiting')
      const active = row => !done && ['waiting','queued','running','uploading'].includes(row.state)
      const groups = { 全部: rows, [ready ? '待导入' : '进行中']: rows.filter(active),
        [ready ? '已跳过' : '需处理']: rows.filter(row => !active(row) && row.state !== 'done') }
      if (!ready) {
        if (counts.failed) groups['失败'] = rows.filter(row => row.state === 'failed')
        if (counts.review) groups['待复核'] = rows.filter(row => row.state === 'review')
      }
      if (ready) {
        for (const row of groups['已跳过']) {
          const reason = row.reason || ''
          const label = /重复|重名|冲突|已存在/.test(reason) ? '重复或冲突' : /超过/.test(reason) ? '超限' : /空文件/.test(reason) ? '空文件' : /不支持/.test(reason) ? '不支持' : '其他'
          ;(groups[label] ||= []).push(row)
        }
      }
      const list = groups[filter] || rows
      const pages = Math.ceil(list.length / 50), current = Math.max(0, Math.min(page, pages - 1))
      const size = n => n == null ? '' : n >= 1048576 ? (n / 1048576).toFixed(1) + ' MB' : n >= 1024 ? Math.ceil(n / 1024) + ' KB' : n + ' B'
      const bytes = rows.filter(row => row.state === 'waiting').reduce((sum, row) => sum + row.size, 0)
      const stages = ['上传文件','解析内容','写入索引']
      const stage = ready || uploading || phase === 'pending' ? 0 : done ? 3 : rows.some(row => row.stage === '向量化') ? 2 : 1
      const header = h('div', { className: 'wk-bar wk-import-head' },
        h('div', { className: 'wk-crumb' }, icon(ready ? 'Folder' : 'Upload', 18), h('strong', null, name)),
        ready && h('small', null, size(bytes)))
      const content = [
        h('div', { key: 'filters', className: 'wk-segments' }, Object.entries(groups).map(([label, items]) => h('button', {
          type: 'button', key: label, 'aria-pressed': label === filter, onClick: () => { choose(label); turn(0) } }, label, h('small', null, items.length)))),
        h('ul', { key: 'list', className: 'wk-import-list' }, list.slice(current * 50, current * 50 + 50).map((row, i) => h('li', { key: row.index ?? row.path + i },
          icon('FileText', 17), h('div', null, h('span', { title: row.path }, row.path),
            h('small', null, [size(row.size), row.error?.stage, row.reason, row.total && row.done + ' / ' + row.total].filter(Boolean).join(' · '))),
          inspect && row.jobId && ['failed','review'].includes(row.state) ? button(row.state === 'review' ? '查看复核' : '查看任务', () => { fold(true); inspect(item.root, row.jobId) }) : h('span', { className: 'wk-status ' + row.state }, row.state === 'uploading' ? Math.round(row.loaded / row.size * 100) + '%' : row.stage || (row.saved && row.state === 'waiting' ? '已上传' : importLabels[row.state])),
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
        h('div', { className: 'wk-bar' },
          h('h3', null, h('button', { type:'button', 'aria-expanded': !folded, onClick: () => fold(!folded) },
            icon(folded ? 'ChevronRight' : 'ChevronDown'), done ? '导入结果' : phase === 'pending' ? '等待上传结束' : uploading ? '正在上传' : '后台解析')),
          h('small', { title:name }, name),
          !done && h('progress', { 'aria-label': '导入进度', value: uploading ? uploaded : complete, max: rows.length }),
          h('span', { role: 'status', 'aria-atomic': true }, summary),
          done && rows.some(retryable) && button('重试未成功项', () => queue.start(true)),
          phase === 'pending' ? button('结束上传并处理已保存项', () => queue.finishUpload().catch(err => warn(err.message))) : done ? button('关闭结果', queue.dismiss) : button('取消剩余导入', () => queue.cancel())),
        !done && h('ol',{className:'wk-import-steps','aria-label':'导入步骤'}, stages.map((label,i)=>h('li',{key:label,'aria-current':i === stage ? 'step' : undefined,className:i < stage ? 'is-complete' : ''},h('span',null,i+1),label))),
        (error || state.warning) && h('output', { role: 'alert' }, error || state.warning),
        !folded && content)
    }
