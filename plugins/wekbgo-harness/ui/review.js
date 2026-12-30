    const reviewLabel = mark => ({确认:'已确认',跳过:'已跳过'}[mark] || '待核对')
    function reviewQueue(pages, record) {
      const status = n => record.marks?.[n]
      const pending = pages.filter(n => !['确认','跳过'].includes(status(n)))
      const skipped = pages.filter(n => status(n)==='跳过')
      const start = pending.includes(record.page) ? record.page : pending[0] || skipped[0] || pages[0]
      return {pending,skipped,start,confirmed:pages.length-pending.length-skipped.length}
    }
    function CorrectionEditor({label,initial,limit,save,cancel,saving,allowSame}) {
      const editor = useRef()
      const [value,change] = useState(initial)
      const [error,fail] = useState('')
      const valid = value.trim() && value.length<=limit && (allowSame || value.trim()!==initial.trim())
      function discard() {
        if (value===initial || window.confirm('放弃未保存的修改？')) cancel()
      }
      async function submit() {
        if (saving || !valid) return
        fail('')
        try { await save(value.trim()) } catch(e) { if (e.message!=='已取消') fail(e.message || '保存失败') }
      }
      useEffect(()=>{
        if (value===initial && !saving) return
        const protect = e => { e.preventDefault(); e.returnValue = '' }
        const panel = editor.current?.closest('.wk-panel')
        const guard = e => {
          if (e.target.closest('.wk-reader') || !e.target.closest('button,a,summary')) return
          if (saving || !window.confirm('放弃未保存的修改？')) { e.preventDefault(); e.stopPropagation() }
          else cancel()
        }
        panel?.addEventListener('click',guard,true)
        window.addEventListener('beforeunload',protect)
        return ()=>{ window.removeEventListener('beforeunload',protect); panel?.removeEventListener('click',guard,true) }
      },[value!==initial,saving])
      return h('div',{ref:editor,className:'wk-correction',onKeyDown:e=>{
        if (e.nativeEvent.isComposing || saving) return
        if (e.key==='Escape') { e.stopPropagation(); discard() }
        if (e.key==='Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); submit() }
      }}, h('textarea',{'aria-label':label,autoFocus:true,value,readOnly:saving,rows:limit===2000?6:12,onChange:e=>change(e.target.value)}),
      h('div',{className:'wk-bar'},h('div',{className:'kb-actions'},
        h('button',{type:'button',className:'wk-primary',onClick:submit,disabled:saving || !valid,title:'Ctrl + Enter'},saving?'正在保存…':'保存并索引'),
        button('取消',discard,saving)),h('small',{role:value.length>limit?'alert':undefined},value.length+' / '+limit)),
      error && h('p',{role:'alert'},error))
    }
    function ReviewSummary({ task, path, pages, request, run, retry, blocked }) {
      const [record, setRecord] = useState({})
      const revision = task.report?.revisions?.[path] || task.revision
      useEffect(() => {
        let disposed = false
        if (revision) request('reviewMarks', { mode: 'get', path, revision, jobId: task.reviewJobId || task.id }).then(value => { if (!disposed) setRecord(value) }).catch(() => {})
        return () => { disposed = true }
      }, [path, revision, task.id])
      const {confirmed,pending,skipped,start} = reviewQueue(pages,record)
      const open = page => run('review', { path, id: task.id, page })
      const report = task.report || {}
      return h('section', { className: 'wk-review-summary', 'data-path':path },
        h('strong', {title:path}, path),
        h('div', { className: 'wk-counts' }, report.pages && h('span', null, '已处理 ' + report.pages + ' 页'),
          Number.isInteger(report.indexedPages) && h('span', null, '已索引 ' + report.indexedPages + ' 页'),
          h('strong', null, '待核对 ' + pending.length + ' 页'), h('span', null, '已确认 ' + confirmed + ' 页'), skipped.length>0 && h('span',null,'已跳过 ' + skipped.length + ' 页')),
        confirmed<pages.length && report.issues?.[start] && h('small', null, report.issues[start]),
        h('div', { className: 'kb-actions' },
          h('button', { type: 'button', className: 'wk-primary', onClick: () => open(start), disabled: blocked }, confirmed === pages.length ? '查看已确认页' : !pending.length ? '复核已跳过页' : record.page ? '继续复核' : '开始复核'),
          task.path && h('details', null, h('summary', null, '重新处理'), retry(task))),
        pages.length > 1 && h('label', null, '定位 ', h('select', { value: start, disabled: blocked, onChange: e => open(Number(e.target.value)) },
          pages.map(page => h('option', { key: page, value: page }, '第 ' + page + ' 页 · ' + reviewLabel(record.marks?.[page]))))),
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
