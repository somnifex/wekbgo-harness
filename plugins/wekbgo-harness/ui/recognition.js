    function CapabilityList({ info }) {
      if (!info) return h('small', { role: 'status' }, '正在检查识别能力…')
      if (info.error) return h('small', { role:'alert' }, info.error)
      const state = (label, ok) => h('div', { className:'wk-bar' }, label, h('strong', null, ok == null ? '检测失败' : ok ? '可用' : '未检测到'))
      return h('div', { className:'wk-capabilities' }, state('PDF 文字读取', info.pdf), state('PDF 页面转图片', info.render), state('图片读取', info.image),
        h('div', { className:'wk-bar' }, 'AI 文字识别', h('strong', null, info.model || (['smart','vlm'].includes(info.mode) ? '请配置支持图片的 DSH 模型' : '当前模式未启用'))),
        h('div', { className:'wk-bar' }, '离线文字识别', h('strong', null, info.ocr ? '已安装' : info.model ? '可选，无需安装' : '未检测到')),
        !info.ocr && h('details', null, h('summary', null, '如何在本机离线识别？'), h('p', null, '从发布附件获取适用于 Windows x64 的离线组件包，完整解压后运行 install.cmd，重启 DSH。使用 AI 识别无需安装离线识别引擎。')))
    }
    function RecognitionStatus({ root, version }) {
      const [info, update] = useState()
      const [attempt, refresh] = useState(0)
      const [expanded, toggle] = useState(false)
      useEffect(() => {
        if (!root || !expanded) return
        const ctl = new AbortController()
        update(null)
        settingsRequest('librarySession', {}, ctl.signal, null, root)
          .then(s => settingsRequest('components', {}, ctl.signal, null, root, s.instance))
          .then(res => update(res.data), err => { if (!ctl.signal.aborted) update({ error:err.message }) })
        return () => ctl.abort()
      }, [root, version, attempt, expanded])
      return root && h('details', { onToggle:e=>toggle(e.currentTarget.open) }, h('summary', null, '检查本库生效配置'), h(CapabilityList, { info }), button('重新检测', () => refresh(n => n+1)))
    }
    function RecognitionSummary({ info, parser }) {
      if (!info) return null
      const quality = {fast:'快速', balanced:'均衡', precise:'精细', custom:'自定义'}
      const offline = {fallback:'无视觉模型时使用离线识别', prefer:'优先离线识别', off:'已关闭离线识别'}
      return h('div', { className:'wk-scope-summary' },
        h('strong', null, '视觉模型 · ' + info.model),
        h('small', null, [info.local ? '本库指定策略' : '继承全局模型', parser === 'smart' ? '智能解析' : 'AI 优先', quality[info.quality], offline[info.offline]].join(' · ')))
    }
    const presets = {
      fast:{ visionEdge:1536, parseBudget:16, outputBudget:65536, recognitionScope:'scan' },
      balanced:{ visionEdge:2200, parseBudget:32, outputBudget:131072, recognitionScope:'complex' },
      precise:{ visionEdge:3072, parseBudget:128, outputBudget:524288, recognitionScope:'complex' },
    }
