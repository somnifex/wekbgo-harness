    function ReviewSummary({ task, path, pages, request, run, retry, blocked, openRecognitionSettings }) {
      const [record, setRecord] = useState({})
      const revision = task.revision
      useEffect(() => {
        let disposed = false
        if (revision) request('reviewMarks', { mode: 'get', path, revision, jobId: task.id }).then(value => { if (!disposed) setRecord(value) }).catch(() => {})
        return () => { disposed = true }
      }, [path, revision, task.id])
      const confirmed = pages.filter(page => record.marks?.[page] === '确认').length
      const start = pages.includes(record.page) ? record.page : pages[0]
      const open = page => run('review', { path, id: task.id, page })
      const report = task.report || {}
      return h('section', { className: 'wk-review-summary' },
        h('h3', null, path),
        h('div', { className: 'wk-counts' }, report.pages && h('span', null, '已处理 ' + report.pages + ' 页'),
          Number.isInteger(report.indexedPages) && h('span', null, '已索引 ' + report.indexedPages + ' 页'),
          h('strong', null, '待复核 ' + (pages.length - confirmed) + ' 页'), h('span', null, '已确认 ' + confirmed + ' 页')),
        h('p', null, report.issues?.[start] || task.reason || '请对照原件检查文字和表格。确认仅记录核对进度。'),
        h('div', { className: 'kb-actions' },
          h('button', { type: 'button', className: 'wk-primary', onClick: () => open(start), disabled: blocked }, record.page ? '继续复核' : '开始复核'),
          task.path && retry(task), button('文字识别设置', openRecognitionSettings, blocked), button('检查文字识别能力', () => run('components'), blocked)),
        h('label', null, '定位待复核页 ', h('select', { value: start, disabled: blocked, onChange: e => open(Number(e.target.value)) },
          pages.map(page => h('option', { key: page, value: page }, '第 ' + page + ' 页 · ' + ({ 查看: '已查看', 确认: '已确认', 跳过: '已跳过' }[record.marks?.[page]] || '未查看'))))),
        Object.keys(report.issues || {}).length > 0 && h('details', null, h('summary', null, '查看页面处理说明'),
          Object.entries(report.issues).map(([n, reason]) => h('div', { key: n }, '第 ' + n + ' 页 · ' + reason))))
    }
    function ReviewReader({ openRecognitionSettings, item, run, request, busy, back, image, report }) {
      const { path, page, revision, reviewPages: pages, args } = item
      const [zoom, scale] = useState(100)
      const [record, update] = useState({})
      const [saving, setSaving] = useState(false)
      const index = pages.indexOf(page)
      const heading = useRef()
      const disabled = busy || saving
      const move = target => {
        if (!disabled && pages.includes(target) && target !== page) run('review', { ...args, page: target })
      }
      async function mark(mode) {
        setSaving(true)
        try {
          const next = await request('reviewMarks', { mode, path, revision, page, jobId: args.id })
          update(next)
          if (mode !== '查看') {
            const target = pages.slice(index+1).concat(pages.slice(0,index)).find(n => next.marks[n] !== '确认')
            if (target) move(target)
          }
        } catch (error) { report(error.message || '复核进度保存失败，请重试') }
        finally { setSaving(false) }
      }
      useEffect(() => {
        heading.current?.focus()
        heading.current?.scrollIntoView({ block: 'nearest' })
        mark('查看')
      }, [page, revision])
      function keys(e) {
        if (['INPUT','SELECT','TEXTAREA'].includes(e.target.tagName) || e.ctrlKey || e.metaKey || e.altKey) return
        if (e.key === 'Escape' && !disabled) back()
        if (['ArrowLeft','ArrowRight'].includes(e.key)) { e.preventDefault(); move(pages[index + (e.key === 'ArrowRight' ? 1 : -1)]) }
      }
      return h('section', { className: 'wk-reader wk-review', onKeyDown: keys },
        h('div', { className: 'wk-bar' }, button('返回', back, disabled), h('strong', { ref: heading, tabIndex: -1 }, '第 ' + page + ' 页 · 复核项 ' + (index + 1) + ' / ' + pages.length),
          h('span', { role: 'status' }, { 查看: '已查看', 跳过: '已跳过', 确认: '已确认' }[record.marks?.[page]])),
        h('div', { className: 'kb-actions wk-turn' }, button('上一待复核页', () => move(pages[index-1]), disabled || !index),
          h('select', { 'aria-label': '跳至待复核页', value: page, onChange: e => move(Number(e.target.value)), disabled },
            pages.map(n => h('option', { key: n, value: n }, '第 ' + n + ' 页'))),
          h('input', { key: page, type: 'number', min: 1, max: item.pages, defaultValue: page, style:{ width:'6em' }, 'aria-label':'输入复核页码并回车', disabled,
            onChange: e => e.target.setCustomValidity(pages.includes(Number(e.target.value)) ? '' : '此页不在待复核清单中'),
            onKeyDown: e => { if (e.key === 'Enter' && e.currentTarget.reportValidity()) move(Number(e.currentTarget.value)) } }),
          button('下一待复核页', () => move(pages[index+1]), disabled || index === pages.length-1),
          button('跳过', () => mark('跳过'), disabled), h('button', { type: 'button', className: 'wk-primary', onClick: () => mark('确认'), disabled }, '确认此页')),
        h('div', { className: 'wk-compare' }, h('div', null,
          h('div', { className: 'kb-actions' }, button('缩小', () => scale(zoom - 25), zoom <= 50), button('适应宽度', () => scale(100)), button('放大', () => scale(zoom + 25), zoom >= 300), zoom + '%'),
          h('div', { className: 'wk-scan' }, h('div', { style: { width: zoom + '%' } }, image(item)))),
          h('aside', null, h('strong', null, path), h('p', null, item.issue || '请核对原页'),
            button('文字识别设置', openRecognitionSettings, disabled),
            item.localPDF && button('重新识别此页', () => run('retryPDF', { id: args.id, path, page }), disabled),
            h('p', null, '确认只记录核对进度，不修改原件或索引。'),
            h('pre', null, item.text || '暂无识别文字'))))
    }
    function TrashRow({ row, submit, request, blocked }) {
      const [to, setTo] = useState(row.path)
      const [preview, show] = useState()
      return h('article', { className: 'wk-bin' }, h('strong', null, row.path),
        h('small', null, [row.deleted ? new Date(row.deleted).toLocaleString('zh-CN') : '移入时间未知', row.size + ' 字节', row.key.slice(-8)].join(' · ')),
        h('div', { className: 'kb-actions' }, button(preview ? '收起预览' : '预览', async () => {
          if (preview) return show(null)
          try { show(await request('trashPreview', { path: row.path, key: row.key })) } catch { show({ content: '预览失败，请检查记录' }) }
        }, blocked), h('input', { value: to, 'aria-label': '恢复目标路径', onChange: e => setTo(e.target.value) }),
          button('恢复', () => submit('restore', [{ ...row, revision: preview?.revision }], to.trim()), blocked || !to.trim())),
        preview && (preview.image ? h('img', { src: 'data:image/png;base64,' + preview.image, alt: '首页预览' }) : h('pre', null, preview.content)))
    }
