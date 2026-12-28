// DSH 的 Web 客户端按模块名加载插件，并共享宿主的 React 实例。
window.__ModuleLoader__.load({
  id: 'wekbgo-harness',
  factory(require) {
    const { createElement: h, useState } = require('react')
    const button = (label, onClick, disabled = false) => h('button', { type: 'button', onClick, disabled }, label)
    function Manager({ compatible }) {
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
      const session = require('react').useRef()
      const controller = require('react').useRef()
      async function request(op, args = {}, consent, signal = controller.current.signal) {
        const original = session.current
        const response = await fetch('/api/wekbgo-harness', {
          method: 'POST', headers: { 'Content-Type': 'application/json' }, signal,
          body: JSON.stringify({ session: session.current, op, args, consent }),
        })
        if (!response.ok) throw new Error()
        const result = await response.json()
        if (op !== 'status' && session.current !== original) throw new Error('知识库已切换')
        if (result.error) throw new Error(result.error)
        if (result.targets) {
          if ((consent && !result.nextChannel) || !window.confirm(result.targets.join('\n'))) throw new Error('已取消')
          return request(op, args, result.token)
        }
        return result.data ?? result
      }
      require('react').useEffect(() => {
        const ctl = controller.current = new AbortController()
        return () => ctl.abort()
      }, [])
      require('react').useEffect(() => {
        const poll = new AbortController()
        let timer
        async function refresh() {
          try {
            const status = await request('status', {}, undefined, poll.signal)
            if (poll.signal.aborted) return
            if (session.current && session.current !== status.instance) { setItems([]); select(null); next(null); mark([]); showIssues([]); propose([]); pick([]); report('') }
            session.current = status.instance
            setJob(status)
            timer = setTimeout(refresh, status.state === '进行中' ? 1000 : 6000)
          } catch {
            if (!poll.signal.aborted) {
              report('管理服务未连接')
              timer = setTimeout(refresh, 6000)
            }
          }
        }
        refresh()
        return () => { poll.abort(); clearTimeout(timer) }
      }, [job.state])
      async function run(op, args = {}) {
        if (busy) return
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
            setItems(items.filter(row => !done.has(row.path))); mark([]); next(null)
            report('已归档 ' + done.size + ' 份' + (done.size === data.updates.length ? '' : ' · 部分文件有冲突，请重新读取'))
          } else if (op === 'kb_read' || op === 'review') select({ ...data, args })
          else if (op === 'kb_inspect') {
            if (data.notes != null) showIssues([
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
            mark([]); showIssues([])
            setItems(args.cursor ? items.concat(rows) : rows)
            next(data.cursor ? { ...args, cursor: data.cursor } : null)
            if (data.warning) report(data.warning)
            else if (!rows.length) report('暂无结果')
          }
        } catch (e) { report(e.message?.match(/^[\u4e00-\u9fa5]/) ? e.message : '操作失败') }
        finally { lock(false) }
      }
      async function upload(file) {
        if (!file || busy) return
        if (!file.size || file.size > 128 * 1024 * 1024) { report('文件无效或超过 128 MB'); return }
        if (!window.confirm('保存到资料目录？\n' + file.name)) return
        lock(true)
        let id
        try {
          const bytes = new Uint8Array(await file.arrayBuffer())
          const revision = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)), n => n.toString(16).padStart(2, '0')).join('')
          const upload = await request('upload', { mode: 'start', name: file.name, size: file.size })
          id = upload.id
          for (let offset = 0; offset < bytes.length; offset += 192 * 1024) {
            const chunk = bytes.subarray(offset, offset + 192 * 1024)
            let text = ''
            for (let i = 0; i < chunk.length; i += 8192) text += String.fromCharCode(...chunk.subarray(i, i + 8192))
            await request('upload', { mode: 'append', id, offset, data: btoa(text) })
          }
          const saved = await request('upload', { mode: 'finish', id, revision })
          id = undefined
          setItems([{ path: saved.path, revision }]); mark([]); next(null); showIssues([])
          setJob(await request('kb_import', { path: saved.path, revision }))
          report('')
        } catch (err) { report(err.message?.match(/^[一-龥]/) ? err.message : '导入失败') }
        finally {
          if (id) await request('upload', { mode: 'cancel', id }, undefined, AbortSignal.timeout(5000)).catch(() => {})
          lock(false)
        }
      }
      const action = (name, op, args) => button(name, () => run(op, args), busy || !job.instance)
      function resultRow(row, i) {
        const previous = items[i - 1]
        const samePage = row.snippet && previous?.snippet && previous.path === row.path && previous.page === row.page
        const source = row.path + (row.page ? ' · 第 ' + row.page + ' 页' : '')
        const snippet = row.snippet?.replace(/^#{1,6}\s+/, '')
        return h('div', { key: i, className: 'kb-row' },
          row.path.startsWith('Inbox/') && row.revision && !row.page && h('input', { type: 'checkbox', 'aria-label': '归档 ' + row.path, checked: checked.includes(row), disabled: busy,
            onChange: e => mark(e.target.checked ? [...checked, row] : checked.filter(r => r !== row)) }),
          h('button', { type: 'button', disabled: busy, 'aria-label': snippet ? source + ' · ' + snippet : source,
            onClick: () => run('kb_read', { path: row.path, page: row.page, revision: row.revision || undefined,
              cursor: !row.kind && row.start >= 12000 ? String(Math.max(0, row.start - 200)) : undefined }) },
            !samePage && source, snippet && h('span', null, snippet)),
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
      const find = () => run(search.trim() ? 'kb_search' : 'kb_list', search.trim() ? { query: search.trim() } : {})
      return h('section', { className: 'kb-manager' },
        selected ? h('div', null, button('返回', () => select(null)), h('h3', null, selected.path),
          selected.continuationReview && h('output', null, selected.continuationReview),
          selected.image
            ? reviewImage(selected)
            : h('pre', { key: selected.args.cursor }, selected.content),
          h('div', { className: 'kb-actions' },
            Number(selected.args.cursor) > 0 && action('上一段', 'kb_read', { ...selected.args, revision: selected.revision, cursor: String(Math.max(0, Number(selected.args.cursor) - 12000)) }),
            selected.cursor && action('下一段', 'kb_read', { ...selected.args, revision: selected.revision, cursor: selected.cursor }))) : [
          h('div', { className: 'kb-actions', key: 'search' },
            h('input', { type: 'search', value: search, 'aria-label': '检索知识库', placeholder: '检索知识库', onChange: e => setSearch(e.target.value), onKeyDown: e => { if (e.key === 'Enter') { e.preventDefault(); find() } } }),
            button(search.trim() ? '检索' : '目录', find, busy || !job.instance)),
          h('div', { className: 'kb-actions', key: 'browse' },
            h('input', { ref: filePicker, hidden: true, type: 'file', onChange: e => { const file = e.target.files[0]; e.target.value = ''; upload(file) } }),
            button('导入文件', () => filePicker.current.click(), busy || !job.instance || job.state === '进行中'), action('最近更新', 'kb_list', { mode: 'recent' }), action('收件箱', 'kb_list', { folder: 'Inbox' }), action('检查', 'kb_inspect'), action('整理建议', 'suggestions')),
          suggestions.length > 0 && h('div', { className: 'kb-results', key: 'suggestions' }, suggestions.map((row, i) =>
            h('label', { key: row.id + i, className: 'kb-row' }, row.applied == null && h('input', { type: 'checkbox', checked: picks.includes(row.id), disabled: busy,
              onChange: e => pick(e.target.checked ? [...picks, row.id] : picks.filter(id => id !== row.id)) }),
              h('span', null, row.kind + ' · ' + row.path, row.applied != null && (row.applied ? ' · 已完成' : ' · 版本冲突'),
                h('br'), row.kind === '重复笔记' ? '保留 ' + row.target : row.before, ' → ', row.after))),
            picks.length > 0 && action('确认整理', 'suggestions', { ids: picks })),
          issues.length > 0 && h('ul', { className: 'kb-results', key: 'issues' }, issues.map((v, i) => h('li', { key: i }, v))),
          checked.length > 0 && h('div', { key: 'review' }, action('预览归档', 'organize', { moves: checked.map(row => ({ from: row.path, to: '归档/' + row.path.slice(6), revision: row.revision })) })),
          h('div', { className: 'kb-results', key: 'items' }, items.map(resultRow), cursor && action('更多', 'kb_list', cursor)),
          h('div', { className: 'kb-actions', key: 'job' }, action('检测向量模型','kb_inspect',{probe:'embedding'}), job.state === '进行中' ? action('取消任务', 'cancel', { id: job.id }) : action('重建索引', 'kb_reindex'),
            job.method !== 'kb_update' && ['已取消','已中断','待复核','失败'].includes(job.state) && action('重试', job.method, job.path ? { path: job.path } : { mode: job.mode })),
          job.state && h('div', { className: 'kb-job', key: 'progress', role: 'status' },
            h('span', null, [job.path || '重建索引', job.state, job.state === '进行中' && job.stage, job.total && job.done + ' / ' + job.total,
              job.calls && '调用 ' + job.calls + ' 次', job.usage?.inputReports && '输入 ' + job.usage.inputTokens + ' 词元' + (job.usage.inputReports < job.calls ? '（部分）' : ''),
              job.outputTokens && (job.usage?.outputReports === job.calls ? '输出 ' : '输出预算已用 ') + job.outputTokens + ' 词元', job.cached && '复用 ' + job.cached + ' 页',
              job.embeddings && '向量化 ' + job.embeddings + ' 段', job.reused && '复用 ' + job.reused + ' 段', job.reason, job.warning].filter(Boolean).join(' · ')),
            job.state === '进行中' && h('progress', job.total ? { value: job.done, max: job.total } : {}),
            job.report?.review && h('div', null, Object.entries(Array.isArray(job.report.review) ? { [job.path]: job.report.review } : job.report.review).map(([path,pages]) => pages.length ? h('div', { key: path }, path + ' · 待复核',
              h('div', { className: 'kb-actions' }, pages.map(page => h('button', { key: page, type: 'button', disabled: busy, onClick: () => run('review', { path, page, id: job.id }) }, '第 ' + page + ' 页')))) : null))),
          compatible && h('div', { className: 'kb-actions', key: 'test' }, h('select', { value: probe, 'aria-label': '检测内容', onChange: e => setProbe(e.target.value) },
            Object.entries({ basic: '版面与文字', full: '全部', image: '图像', table: '表格', formula: '公式' }).map(([k,v]) => h('option',{key:k,value:k},v))), action('检测 MinerU','kb_inspect',{probe})),
        ], h('output', null, busy ? '处理中' : message))
    }
    async function settingsRequest(op, args, signal) {
      const response = await fetch('/api/wekbgo-harness', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ op, args }), signal,
      })
      const data = await response.json()
      if (!response.ok || data.error) throw new Error()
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
    function Settings({ form, ctx }) {
      const [manage, open] = useState(false)
      const [draft, setDraft] = useState({})
      const [base, setBase] = useState()
      const [message, setMessage] = useState('')
      const [busy, setBusy] = useState(false)
      if (!form?.state || form.state.status !== 'ready') return h('p', { role: 'status' }, '设置未就绪')
      const { value, writable, revision } = form.state
      if (value.configVersion != null && value.configVersion !== 1) return h('p', { role: 'alert' }, '配置版本不兼容')
      const current = { keepImages: true, keepTables: true, ...value, ...draft }
      const edit = (key, next, extra) => {
        if (!Object.keys(draft).length) setBase({ revision, value })
        setDraft({ ...draft, [key]: next, ...extra })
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
      const channel = (key, model = true) => [
        field(key + 'Url', '服务地址', null, { type: 'url', required: true }),
        model && field(key + 'Model', '模型名称', null, { required: true }),
        secret(key),
      ]
      async function save(event) {
        event.preventDefault()
        if (busy || !writable) return
        const ops = Object.entries(draft).filter(([key, v]) => value[key] !== v).map(([key, v]) => ({ op: 'set', path: [key], value: v }))
        if (!ops.length) return
        if (current.parser === 'mineru' && current.mineruMode === 'cloud' && !current.mineruCredential) { setMessage('请先保存凭据'); return }
        if (compatible && !current.mineruUrl.startsWith('https://')) { setMessage('请使用 HTTPS 地址'); return }
        if (current.parser === 'mineru' && ['self', 'cloud'].includes(current.mineruMode) && !current.parseAll) { setMessage('请确认原件上传范围'); return }
        if (base.revision !== revision) {
          const labels = Array.from(event.currentTarget?.querySelectorAll('label') || [])
            .filter(label => { const name = label.querySelector('[name]')?.name; return name && base.value[name] !== value[name] })
            .map(label => label.querySelector('span').textContent)
          setMessage('设置已更新，未保存' + (labels.length ? ' · ' + [...new Set(labels)].join('、') : ''))
          return
        }
        if (ops.some(op => op.path[0].startsWith('embedding') || op.path[0] === 'queryPrefix') && !window.confirm('更改向量模型后需要重建索引，继续保存？')) return
        setBusy(true)
        try {
          const root = ops.find(op => op.path[0] === 'root')
          if (root) {
            const response = await fetch('/api/wekbgo-harness', {
              method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ op: 'checkRoot', args: { root: root.value } }),
            })
            const result = await response.json()
            if (!result.root) { setMessage(result.error || '目录不可用'); return }
            if (!window.confirm('切换知识库并中止当前任务？\n' + result.root)) return
            root.value = result.root
          }
          const response = await fetch('/api/wekbgo-harness', {
            method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ op: 'validateSettings', args: draft }),
          })
          let validation = await response.json()
          if (validation.layout) {
            if (!window.confirm('发送一张合成样张检测布局服务？\n' + validation.layout)) return
            setMessage('正在检测布局服务')
            const probe = await fetch('/api/wekbgo-harness', {
              method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ op: 'probeLayout', consent: validation.consent }),
            })
            validation = await probe.json()
          }
          if (!validation.ok) { setMessage(validation.error || '设置无效'); return }
          if (!await form.mutate(ops, base.revision)) { setMessage('未保存，请重新载入设置'); return }
          setDraft({}); setMessage('已保存')
        } catch { setMessage('保存失败') } finally { setBusy(false) }
      }
      const group = (name, ...fields) => h('fieldset', null, h('legend', null, name), ...fields.flat())
      return h('form', { className: 'wekbgo-settings', onSubmit: save },
        h('style', null, css),
        group('知识库', field('root', '知识库目录', null, { required: true }),
          h('div', { className: 'kb-actions' },
            picker && button('选择目录', async () => {
              try { const path = await (picker.pick ? picker.pick() : picker.pickDirectory()); if (path) edit('root', path) }
              catch { setMessage('无法打开目录') }
            }, busy || !writable),
            button(manage ? '收起' : '管理知识库', () => open(!manage), !!Object.keys(draft).length)),
          manage && !Object.keys(draft).length && h(Manager, { key: revision, compatible })),
        group('文档解析', field('parser', '复杂文档解析', { auto: '自动选择', local: '仅本地解析', vlm: '视觉模型', mineru: 'MinerU' }),
          field('keepImages', '保留图片引用'), field('keepTables', '保留表格结构'),
          current.parser === 'mineru' && field('mineruMode', '接入方式', { compatible: 'OpenAI 兼容接口', self: '自部署服务', cloud: '官方云服务', local: '本地组件' }),
          current.parser === 'mineru' && ['compatible','self'].includes(current.mineruMode) && channel('mineru', compatible),
          current.parser === 'mineru' && current.mineruMode === 'cloud' && secret('mineru'),
          compatible && field('mineruLayout', '版面分析', { auto: '自动选择', native: 'MinerU', local: '本地模型', service: '独立服务', vision: '视觉模型', page: '整页识别' }),
          compatible && current.mineruLayout === 'local' && field('layoutModel', '布局模型文件', null, { required: true, pattern: '.*[.]onnx' }),
          compatible && current.mineruLayout === 'service' && [field('layoutUrl', '布局服务地址', null, { type: 'url', required: true }), secret('layout')],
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
          current.embeddingProvider === 'local' ? field('embeddingPackage', '自定义模型目录', null, { placeholder: '默认使用词形匹配' }) : current.embeddingProvider !== 'bge' && channel('embedding'),
          ['openai','ollama'].includes(current.embeddingProvider) && [field('embeddingTokenizer', '分词器文件'), current.embeddingTokenizer && [
            field('embeddingLimit', '输入词元上限', null, { type: 'number', min: 8, max: 1048576, required: true }), field('queryPrefix', '查询前缀')]],
          current.embeddingProvider === 'local' && current.embeddingPackage && !current.embeddingPackage.includes('#sha256=') && field('embeddingDigest', '清单校验值', null, { required: true, pattern: '[0-9a-fA-F]{64}' }),
          field('queryExpansion', '扩展查询')),
        group('重排', field('rerank', '重排检索结果'), current.rerank && channel('rerank')),
        h('footer', null, h('span', { role: 'status' }, message),
          h('button', { type: 'reset', disabled: busy, onClick: e => { e.preventDefault(); setDraft({}); setMessage('') } }, '重置'),
          h('button', { type: 'submit', disabled: busy || !writable || !Object.keys(draft).length }, busy ? '保存中' : '保存')))
    }
    const css = [
      '.wekbgo-settings{font:inherit;color:inherit;container-type:inline-size;max-width:720px;width:100%}',
      '.wekbgo-settings .kb-actions{display:flex;align-items:center;gap:8px;flex-wrap:wrap;margin-block:8px}',
      '.wekbgo-settings .kb-actions input{flex:1 1 160px}',
      '.wekbgo-settings .kb-job{font-size:14px;line-height:1.65;margin-block:12px}.wekbgo-settings progress{display:block;width:100%;height:5px;margin-block:8px;accent-color:#2460cb}',
      '.wekbgo-settings .kb-manager{margin-block:12px;border-block:1px solid color-mix(in srgb,currentColor 15%,transparent);overflow-wrap:anywhere}',
      '.wekbgo-settings .kb-results,.wekbgo-settings pre{max-height:340px;overflow:auto;white-space:pre-wrap;font:inherit}',
      '.wekbgo-settings .kb-row{display:flex;align-items:center;gap:8px}.wekbgo-settings .kb-row input{flex:none}',
      '.wekbgo-settings .kb-results button{display:block;text-align:start;width:100%;line-height:1.5;padding:8px 2px;border:none;border-radius:0;border-bottom:1px solid color-mix(in srgb,currentColor 12%,transparent)}',
      '.wekbgo-settings .kb-row button.kb-source{width:auto;flex:none;padding-inline:8px}',
      '.wekbgo-settings .kb-results button span{display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;white-space:normal;overflow:hidden;opacity:.78}',
      '.wekbgo-settings label.kb-row span{white-space:normal;overflow-wrap:anywhere;opacity:1}',
      '.wekbgo-settings fieldset{min-width:0;padding:14px 0 24px;border:0;margin:0}',
      '.wekbgo-settings legend{font-size:16px;font-weight:600;padding:0}',
      '.wekbgo-settings label{display:grid;grid-template-columns:minmax(134px,36%) minmax(0,1fr);align-items:center;gap:8px;padding:5px 0}',
      '.wekbgo-settings input,.wekbgo-settings select,.wekbgo-settings button{box-sizing:border-box;font:inherit;color:inherit;background:transparent;border-radius:6px;border:1px solid color-mix(in srgb,currentColor 30%,transparent);padding:8px 12px;min-width:0;min-height:44px}',
      '.wekbgo-settings option{background:Canvas;color:CanvasText}',
      '.wekbgo-settings input[type=checkbox]{width:20px;height:20px;min-height:20px;accent-color:#2460cb}',
      '.wekbgo-settings footer{display:flex;align-items:center;justify-content:flex-end;gap:10px;padding:15px 0;border-top:1px solid color-mix(in srgb,currentColor 15%,transparent)}',
      '.wekbgo-settings footer span{margin-right:auto}',
      '.wekbgo-settings button{cursor:pointer;padding-inline:20px}',
      '.wekbgo-settings button[type=submit]{background:#245bc8;color:#fff;border-color:transparent}',
      '.wekbgo-settings footer button[type=submit]:disabled{background:#e5e7eb;color:#374151;-webkit-text-fill-color:currentColor;border:1px solid #c1c6cf;opacity:1}',
      '.wekbgo-settings button:disabled{opacity:.55;cursor:default}',
      '.wekbgo-settings button:enabled:hover{background-color:color-mix(in srgb,currentColor 7%,transparent)}.wekbgo-settings button[type=submit]:enabled:hover{background:#194cae}.wekbgo-settings .kb-results button:focus-visible{outline-offset:-2px}',
      '.wekbgo-settings :focus-visible{outline:2px solid #4988ed;outline-offset:2px}',
      '@container (width<460px){.wekbgo-settings label{grid-template-columns:minmax(0,1fr);padding:9px 0}.wekbgo-settings label:has(input[type=checkbox]){grid-template-columns:1fr auto}}',
    ].join('')
    return {
      inject: ['slots'],
      apply(ctx) {
        ctx.slots.inject('plugins.row.config', () => ctx.slots.register({
          name: 'plugins.row.config', key: 'wekbgo-harness#wekbgo-harness', locale: 'wekbgo-harness',
        }, ({ view, form }) => view === 'summary' ? 'WeKBGo-Harness' : h(Settings, { form, ctx })))
      },
    }
  },
  meta: () => ({ stylesheets: {} }),
})
