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
      const current = { listPageSize: 50, mineruSkipTlsVerify: true, keepImages: true, keepTables: true, windowsCompatibility: false, ...value, ...draft }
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
        else Object.assign(input, { value: current[key] ?? '', onChange: e => edit(key, key === 'listPageSize' ? Number(e.target.value) : attrs.type === 'number' ? e.target.valueAsNumber : e.target.value) })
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
          managed && !dirty && h(Manager, { key: managed.root, root: managed.root, name: managed.name, pageSize: value.listPageSize, imports, compatible }),
          rows.length > 0 && field('root', '默认知识库目录', null, { required: true, placeholder: rootExample, list: 'wk-roots' }),
          h('datalist', { id: 'wk-roots' }, rows.map(row => h('option', { key: row.root, value: row.root }, row.name))),
          field('listPageSize', '文档每页数量', { 30: '30 条', 50: '50 条', 100: '100 条' }),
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
        !sharedImports && imports.panels(rows),
        h('footer', null, h('span', { role: 'status' }, message),
          h('button', { type: 'reset', disabled: busy, onClick: e => { e.preventDefault(); setBase(null); setDraft({}); setMessage('') } }, '重置'),
          h('button', { type: 'submit', disabled: busy || !writable || !Object.keys(draft).length }, busy ? '保存中' : '保存')))
    }
