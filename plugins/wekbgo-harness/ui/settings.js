    async function settingsRequest(op, args, signal, consent, root, session, scopeRoot, recognition) {
      const response = await fetch('/api/wekbgo-harness', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ op, args, consent, root, session, scopeRoot, recognition }), signal,
      })
      const data = await response.json()
      signal?.throwIfAborted()
      if (!response.ok || data.error) throw new ManagementError(data.error)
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
    function VisionPicker({ current, disabled, change, manual, scope, inherited, global, inherit }) {
      const [models, setModels] = useState([])
      const [loaded, finish] = useState(false)
      const [custom, setCustom] = useState(false)
      const provider = current.visionProvider, model = current.visionModel
      const identity = JSON.stringify([scope?.root, inherited, current.visionSelection, provider, model])
      require('react').useEffect(() => {
        const controller = new AbortController()
        settingsRequest('visionModels', {}, controller.signal).then(result => setModels(result.models), () => {}).finally(() => finish(true))
        return () => controller.abort()
      }, [])
      const index = models.findIndex(m => m.provider === provider && m.model === model)
      const fixed = !!provider || current.visionSelection === 'fixed'
      const mode = inherited ? 'inherit' : fixed ? (custom || index < 0 ? 'manual' : String(index)) : current.visionSelection
      function choose(e) {
        const id = e.target.value
        setCustom(id === 'manual')
        if (id === 'inherit') return inherit()
        if (id === 'manual') return change(provider || '', model || '', 'fixed')
        const route = models[id]
        change(route?.provider || '', route?.model || '', route ? 'fixed' : id)
      }
      return h('div', { className:'wk-vision' },
        h('label', null, h('span', null, manual ? '布局视觉模型' : '视觉模型'),
          h('select', { name:'visionSelection', disabled, value:mode, onChange:choose },
            scope && h('option', { value:'inherit' }, '继承全局 · ' + modelName(global)),
            h('option', { value:'auto' }, '自动选择可用视觉模型'),
            !manual && h('option', { value:'current' }, '仅跟随对话模型'),
            ...models.map((m, i) => h('option', { key:i, value:i }, m.label)),
            h('option', { value:'manual' }, '手动指定模型'))),
        loaded && !models.length && h('small', {role:'status'}, '未发现支持图片的模型。可在 DSH 配置视觉模型，或手动指定。'),
        mode === 'manual' && (manual || ['visionProvider','visionModel'].map((name,i) => h('label', { key:name },
          h('span', null, i ? '模型名称' : '提供方'), h('input', { name, disabled, required:true, value:current[name] || '',
            onChange:e => change(i ? provider : e.target.value, i ? e.target.value : model, 'fixed') })))),
        h('div', { className:'wk-setting-source' },
          scope && !inherited && button('恢复模型继承', inherit, disabled),
          provider && model && h(ModelProbe, { key:identity, provider, model, disabled })))
    }
    function ModelProbe({ provider, model, disabled }) {
      const [status, report] = useState('')
      const pending = useRef()
      useEffect(() => () => pending.current?.abort(), [])
      async function probe() {
        if (!window.confirm('发送测试图片到 ' + provider + ' · ' + model + '？')) return
        const controller = pending.current = new AbortController()
        report('检测中')
        try {
          const result = await settingsRequest('probeVision', { provider, model }, controller.signal)
          report(result.ok ? '当前模型测试通过' : '检测失败')
        } catch { if (!controller.signal.aborted) report('检测失败') }
      }
      return h('div', { className:'kb-actions' }, button('测试视觉模型', probe, disabled || status === '检测中'), h('output', null, status))
    }
    function Settings({ form, ctx, initial = {}, standalone, onDirty, onSaving, sharedImports }) {
      const localImports = useImports()
      const imports = sharedImports || localImports
      const [version, setVersion] = useState('')
      useEffect(() => {
        const controller = new AbortController()
        settingsRequest('version', {}, controller.signal).then(data => setVersion(data.version), () => {})
        return () => controller.abort()
      }, [])
      const [section, choose] = useState(initial.section || '基本信息')
      const [scopeRoot, setScope] = useState(initial.scopeRoot || '')
      const [reset, setReset] = useState([])
      const [manage, open] = useState('')
      const [editor, setEditor] = useState(null)
      const [draft, setDraft] = useState({})
      const [base, setBase] = useState()
      const [message, setMessage] = useState('')
      const [busy, setBusy] = useState(false)
      const dirty = reset.length > 0 || !!Object.keys(draft).length
      const pending = useRef()
      useEffect(() => () => pending.current?.abort(), [])
      useEffect(() => { onDirty?.(dirty) }, [dirty, onDirty])
      useEffect(() => { setMessage('') }, [form?.state?.value.root])
      if (!form?.state || form.state.status !== 'ready') return h('p', { role: 'status' }, '设置未就绪')
      const { value, writable, revision } = form.state
      if (value.configVersion != null && value.configVersion !== 1) return h('p', { role: 'alert' }, '配置版本不兼容')
      const rows = catalog(value)
      const scope = rows.find(item => item.root === scopeRoot)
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
      const defaults = { visionProvider:'', visionModel:'', reviewPreset:'', ...presets.balanced, recognitionQuality:'balanced', recognitionScope: value.parseAll ? 'all' : 'complex', visionSelection:'auto', offlineOcr:'fallback', allowWholeDocument:false, listPageSize: 50, mineruSkipTlsVerify: true, keepImages: true, keepTables: true, windowsCompatibility: false, ...value,
        ...(!value.splitDelivery && value.parseAll && { recognitionScope:'all', allowWholeDocument:value.parser === 'mineru' }),
      }
      const saved = mergeRecognition(defaults, scope)
      const kept = updateOverrides(scope?.recognition, {}, reset)
      const current = { ...mergeRecognition(defaults, { ...scope, recognition:kept }), ...draft }
      const recognition = updateOverrides(kept, draft, [], current)
      const groups = Object.keys(recognitionGroups).filter(group => hasOverride(recognition, group))
      function inherit(group) {
        setBase(prev => prev || { revision, value })
        const keys = group ? [group] : Object.keys(recognitionGroups)
        setReset(prev => [...new Set([...prev, ...keys])])
        setDraft(prev => updateOverrides(prev, {}, keys))
        setMessage('')
      }
      const ai = ['smart','vlm'].includes(current.parser)
      const edit = (key, next, extra) => {
        setBase(prev => prev || { revision, value })
        const resetConsent = key === 'mineruMode' || key === 'parser'
        const preset = key === 'recognitionQuality' && presets[next]
        const custom = ['parseBudget','outputBudget','visionEdge','recognitionScope'].includes(key)
        setDraft(prev => ({ ...prev, [key]: next, ...extra, ...preset, ...(custom && { recognitionQuality:'custom' }),
          ...(resetConsent && !scope && { parseAll:false, allowWholeDocument:false, recognitionScope:next === 'vlm' ? 'all' : 'complex' }) }))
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
        if (scopeRoot && !scope) { setMessage('知识库已移除，请重新打开设置'); return }
        const { revoke, ...changes } = draft
        const scoped = scope && Object.keys(changes).some(k => recognitionFields.includes(k))
        const globalChange = !scope && Object.keys(changes).some(k => recognitionFields.includes(k) || k === 'allowWholeDocument' || k === 'mineruMode')
        if (globalChange && (ai || current.parser === 'mineru')) {
          changes.splitDelivery = true
          changes.recognitionScope = current.recognitionScope
          changes.allowWholeDocument = current.allowWholeDocument
          changes.parseAll = ai ? current.recognitionScope === 'all' : compatible ? current.parseAll : current.allowWholeDocument
        }
        const ops = Object.entries(changes).filter(([k]) => !scope || !recognitionFields.includes(k) && !['parseAll','allowWholeDocument'].includes(k)).filter(([key, v]) => value[key] !== v).map(([key, v]) => ({ op: 'set', path: [key], value: v }))
        if (globalChange) {
          const next = { ...defaults, ...changes }
          const updated = rows.map(row => {
            const before = mergeRecognition(defaults, row)
            const after = mergeRecognition(next, row)
            const removeGrant = row.pageGrant && grantChanged(before, after)
            if (!removeGrant && (row.registration || !['smart','vlm'].includes(after.parser))) return row
            const copy = { ...row, registration:row.registration || crypto.randomUUID() }
            if (removeGrant) delete copy.pageGrant
            return copy
          })
          if (updated.some((row,i) => row !== rows[i])) ops.push(setting('libraries', updated))
        }
        if (scope && (scoped || revoke || reset.length)) {
          const row = { ...scope, registration:scope.registration || crypto.randomUUID() }
          if (groups.length) row.recognition = recognition
          else delete row.recognition
          if (revoke || grantChanged(saved, mergeRecognition(defaults, row))) delete row.pageGrant
          ops.push(setting('libraries', rows.map(r => r === scope ? row : r)), setting('librariesInitialized', true))
        }
        if (!ops.length) return
        if (current.parser === 'mineru' && current.mineruMode === 'cloud' && !current.mineruCredential) { setMessage('请先保存凭据'); return }
        if (current.parser === 'mineru' && ['self', 'cloud'].includes(current.mineruMode) && !current.allowWholeDocument) { setMessage('请确认原件上传范围'); return }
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
            const pendingRows = ops.find(op => op.path[0] === 'libraries')
            const rows = pendingRows?.value || catalog(value)
            const existing = rows.find(row => row.root === root.value)
            let path
            try { path = await checkedRoot(root.value, rows.filter(row => row !== existing), controller.signal) }
            catch (err) { setMessage(err.message); return }
            if (controller.signal.aborted || !path) return
            root.value = existing?.root || path
            const nextRows = existing ? rows : [...rows, { root: path, name: directoryName(path), registration:crypto.randomUUID(), smartDefault:true }]
            if (pendingRows) pendingRows.value = nextRows
            else ops.push(setting('libraries', nextRows))
            ops.push(setting('librariesInitialized', true))
          }
          const patch = Object.fromEntries(ops.filter(op => op.path[0] !== 'libraries').map(op => [op.path[0], op.value]))
          let validation = await settingsRequest('validateSettings', patch, controller.signal, undefined, undefined, undefined, scope?.root, scope && recognition)
          if (validation.layout) {
            if (!window.confirm('发送一张合成样张检测布局服务？\n' + validation.layout)) return
            setMessage('正在检测布局服务')
            validation = await settingsRequest('probeLayout', {}, controller.signal, validation.consent)
          }
          if (!validation.ok) { setMessage(validation.error || '设置无效'); return }
          controller.signal.throwIfAborted()
          if (!await form.mutate(ops, base.revision)) { setMessage('未保存，请重新载入设置'); return }
          setBase(null); setDraft({}); setReset([]); setMessage('已保存')
        } catch (err) {
          if (!controller.signal.aborted) setMessage(err.message || '保存失败')
        } finally { setBusy(false); onSaving?.(false) }
      }
      const source = (key, name) => scope && h('div', { className:'wk-setting-source', key:'source-' + key },
        groups.includes(key) ? [h('small', { key:'local' }, '本库自定义'), button('恢复' + name + '继承', () => inherit(key), busy || !writable)]
          : h('small', null, key === 'parser' && scope.smartDefault && value.parser === 'auto' ? '新库默认智能解析' : '继承全局'))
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
          managed && !dirty && h(Manager, { openRecognitionSettings: () => { setScope(managed.root); choose('文档解析'); document.querySelector('.wekbgo-settings [name=parser]')?.focus() }, key: managed.root, root: managed.root, name: managed.name, pageSize: value.listPageSize, imports, compatible }),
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
        group('文档解析', h('strong', null, '文档解析与文字识别（OCR）'),
          h('label', null, h('span', null, '设置范围'), h('select', { value:scope?.root || '', disabled:dirty || busy, onChange:e=>{ setScope(e.target.value); setReset([]); setMessage('') } },
            h('option', { value:'' }, '全局默认设置'), rows.map(row=>h('option',{key:row.root,value:row.root},row.name)))),
          scopeRoot && !scope && h('strong', {role:'alert'}, '知识库已移除，请重新打开设置'),
          scope && h('div', { className:'wk-scope-summary' },
            h('div', { className:'kb-actions' }, h('strong', null, groups.length ? '本库自定义 ' + groups.length + ' 项' : '继承全局设置'),
              groups.length > 0 && button('全部恢复继承', () => inherit(),busy || !writable),
              scope.pageGrant && button('撤销页图授权', () => edit('revoke', true),busy || !writable || draft.revoke),
              draft.revoke && h('small', null, '保存后撤销本库授权并停止相关任务')),
            ['smart','vlm'].includes(saved.parser) && h('small', null, '已保存的视觉模型 · ' + modelName(saved)),
            dirty && h('small', null, '下方修改尚未保存。基本信息、混合检索和重排始终为全局设置。')),
          !scopeRoot && h('small', {className:'wk-muted'}, '修改后，继承对应选项的知识库将自动跟随。'),
          field('parser', '解析方式', { smart:'智能解析（推荐）', vlm:'AI 优先', local:'仅本地解析', auto:'自动选择（旧版，仅本机）', ...(!scope || value.parser === 'mineru' ? { mineru:'MinerU' } : {}) }),
          source('parser','解析方式'),
          h('div', {className:'wk-recognition-info'}, ai ? '直接读取可用文字，按下方范围识别扫描件和图片。首次发送页图前需确认接收模型。' : current.parser === 'mineru' ? '使用专业文档解析服务。' : '在本机读取文字。识别扫描件需要离线文字识别，也可以选择智能解析。'),
          ai && current.visionSelection === 'current' && h('small', null, '请在支持图片的对话中导入。管理页没有当前对话，将按离线设置处理。'),
          ai && h(VisionPicker, {
            key:scope?.root || 'global', scope, current, inherited:scope && !groups.includes('vision'), global:defaults, disabled:busy || !writable,
            inherit:() => inherit('vision'),
            change:(provider, model, selection) => edit('visionSelection', selection, { visionProvider:provider, visionModel:model }),
          }),
          ai && [
            field('offlineOcr','离线文字识别', {fallback:'没有视觉模型时使用',prefer:'优先使用本机识别',off:'不使用'}), source('offlineOcr','离线识别'),
            field('recognitionQuality','识别质量',{fast:'快速',balanced:'均衡',precise:'精细',custom:'自定义'}),
            field('recognitionScope','识别范围',{scan:'扫描页及不可靠文字',complex:'扫描页与复杂页面',all:'全部非空白页'}), source('quality','识别质量与参数')],
          scope && h(RecognitionStatus, { root:scope.root, version:revision }),
          field('keepImages', '保留图片引用'), source('keepImages','图片引用'), field('keepTables', '保留表格结构'), source('keepTables','表格结构'),
          scope && current.parser === 'mineru' && h('small', null, 'MinerU 的连接、布局与原件上传权限请在全局设置中配置。'),
          !scope && current.parser === 'mineru' && field('mineruMode', '接入方式', { compatible: 'OpenAI 兼容接口', self: '自部署服务', cloud: '官方云服务', local: '本地组件' }),
          !scope && current.parser === 'mineru' && ['compatible','self'].includes(current.mineruMode) && channel('mineru', compatible),
          !scope && current.parser === 'mineru' && ['compatible','self'].includes(current.mineruMode) && field('mineruSkipTlsVerify', '跳过 TLS 证书校验'),
          !scope && current.parser === 'mineru' && current.mineruMode === 'cloud' && secret('mineru'),
          !scope && compatible && field('mineruLayout', '版面分析', { auto: '自动选择', native: 'MinerU', local: '本地模型', service: '独立服务', vision: '视觉模型', page: '整页识别' }),
          !scope && compatible && current.mineruLayout === 'local' && field('layoutModel', '布局模型文件', null, { required: true, pattern: '.*[.]onnx', placeholder: 'D:\\Models\\layout.onnx' }),
          !scope && compatible && current.mineruLayout === 'service' && channel('layout', false),
          (!scope && compatible && current.mineruLayout === 'vision') && h(VisionPicker, {
            key:'layout', current, disabled: busy || !writable, change: (provider, model, selection) => edit('visionProvider', provider, { visionModel:model, visionSelection:selection }),
            manual: [field('visionProvider', '视觉模型提供方'), field('visionModel', '视觉模型')],
          }),
          ai && h('details', null, h('summary', null, '高级设置与调用上限'), field('visionEdge', '分区边长（像素）', null, { type: 'number', min: 256, max: 4096, required: true }),
          field('reviewPreset', '复核智能体预设'), source('reviewPreset','复核智能体'),
          field('outputBudget', '输出词元上限', null, { type: 'number', min: 256, max: 2097152, required: true }),
          field('parseBudget', '最多调用次数', null, { type: 'number', min: 1, max: 512, required: true })),
          !scope && compatible && current.mineruLayout === 'vision' && field('outputBudget', '输出词元上限', null, { type:'number',min:256,max:2097152,required:true }),
          !scope && compatible && [field('parseAll', '增强全部页面'), field('parseBudget', '最多调用次数', null, { type: 'number', min: 1, max: 512, required: true })],
          !scope && (current.parser === 'vlm' && current.recognitionScope === 'all' || current.parser === 'mineru' && ['cloud','self'].includes(current.mineruMode)) && field('allowWholeDocument','允许上传完整原件（另行确认）'),
          !scope && current.parser === 'mineru' && current.mineruMode === 'cloud' && field('parseBudget', '最多上传分片数', null, { type: 'number', min: 1, max: 512, required: true })),
        group('混合检索', field('embeddingProvider', '向量模型来源', { local: '本地', bge: '本地语义检索 · BGE', openai: 'OpenAI 兼容接口', ollama: 'Ollama' }),
          current.embeddingProvider === 'local' ? field('embeddingPackage', '自定义模型目录', null, { placeholder: 'D:\\Models\\bge（留空使用词形匹配）' }) : current.embeddingProvider !== 'bge' && channel('embedding'),
          ['openai','ollama'].includes(current.embeddingProvider) && [field('embeddingTokenizer', '分词器文件', null, { placeholder: 'D:\\Models\\bge\\tokenizer.json' }), current.embeddingTokenizer && [
            field('embeddingLimit', '输入词元上限', null, { type: 'number', min: 8, max: 1048576, required: true }), field('queryPrefix', '查询前缀')]],
          current.embeddingProvider === 'local' && current.embeddingPackage && !current.embeddingPackage.includes('#sha256=') && field('embeddingDigest', '清单校验值', null, { required: true, pattern: '[0-9a-fA-F]{64}' }),
          field('queryExpansion', '扩展查询')),
        group('重排', field('rerank', '重排检索结果'), current.rerank && channel('rerank')),
        !sharedImports && imports.panels(rows),
        h('footer', null, h('span', { role: 'status' }, message),
          h('button', { type: 'reset', disabled: busy, onClick: e => { e.preventDefault(); setBase(null); setDraft({}); setReset([]); setMessage('') } }, '重置'),
          h('button', { type: 'submit', disabled: busy || !writable || !dirty || !!(scopeRoot && !scope) }, busy ? '保存中' : '保存')))
    }
