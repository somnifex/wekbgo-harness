    function ReviewSummary({ task, path, pages, request, run, retry, blocked }) {
      const [record, setRecord] = useState({})
      const revision = task.report?.revisions?.[path] || task.revision
      useEffect(() => {
        let disposed = false
        if (revision) request('reviewMarks', { mode: 'get', path, revision, jobId: task.id }).then(value => { if (!disposed) setRecord(value) }).catch(() => {})
        return () => { disposed = true }
      }, [path, revision, task.id])
      const confirmed = pages.filter(page => record.marks?.[page] === '确认').length
      const start = pages.includes(record.page) && record.marks?.[record.page] !== '确认' ? record.page : pages.find(n => record.marks?.[n] !== '确认') || pages[0]
      const open = page => run('review', { path, id: task.id, page })
      const report = task.report || {}
      return h('section', { className: 'wk-review-summary', 'data-path':path },
        h('strong', {title:path}, path),
        h('div', { className: 'wk-counts' }, report.pages && h('span', null, '已处理 ' + report.pages + ' 页'),
          Number.isInteger(report.indexedPages) && h('span', null, '已索引 ' + report.indexedPages + ' 页'),
          h('strong', null, '待复核 ' + (pages.length - confirmed) + ' 页'), h('span', null, '已确认 ' + confirmed + ' 页')),
        report.issues?.[start] && h('small', null, report.issues[start]),
        h('div', { className: 'kb-actions' },
          h('button', { type: 'button', className: 'wk-primary', onClick: () => open(start), disabled: blocked }, confirmed === pages.length ? '查看已确认页' : record.page ? '继续复核' : '开始复核'),
          task.path && h('details', null, h('summary', null, '重新处理'), retry(task))),
        pages.length > 1 && h('label', null, '定位 ', h('select', { value: start, disabled: blocked, onChange: e => open(Number(e.target.value)) },
          pages.map(page => h('option', { key: page, value: page }, '第 ' + page + ' 页 · ' + ({ 查看: '已查看', 确认: '已确认', 跳过: '已跳过' }[record.marks?.[page]] || '未查看'))))),
        Object.keys(report.issues || {}).some(n => Number(n) !== start) && h('details', null, h('summary', null, '其他页面处理说明'),
          Object.entries(report.issues).filter(([n]) => Number(n) !== start).map(([n, reason]) => h('div', { key: n }, '第 ' + n + ' 页 · ' + reason))))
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
