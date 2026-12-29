    function SuspectDetails({ path, page, image, suspects, ratio }) {
      const src = 'data:image/png;base64,' + image
      if (!suspects?.length) return null
      const rows = Array.from(new Map(suspects.map(cell => [[cell.reason, ...cell.box].join('|'), cell])).values())
      return h('details', { className:'wk-suspects' }, h('summary', null, '本地表格检测 · ' + [...new Set(rows.map(row => row.reason))].join('、') + '（' + rows.length + ' 处）'),
        rows.map(({ row, column, reason, box }) => {
          const [left, top, right, bottom] = box
          const x = Math.max(0, left - .08), y = Math.max(0, top - .015)
          const width = Math.min(1, right + .08) - x, height = Math.min(1, bottom + .015) - y
          if (!(width > 0 && height > 0)) return null
          const label = '第 ' + row + ' 行第 ' + column + ' 列 · ' + reason
          return h('details', { key: label + box.join(',') }, h('summary', { style: { cursor: 'pointer', paddingBlock: 6 } }, label),
            h('svg', { viewBox: [x*ratio, y, width*ratio, height].join(' '), role: 'img', 'aria-label': label, style: { display: 'block', width: '100%', maxWidth: 220 * width * ratio / height, overflow: 'hidden', marginInline: 'auto' } },
              h('image', { href: src, width: ratio, height: 1 }),
              h('rect', { x: left*ratio, y: top, width: (right-left)*ratio, height: bottom-top, fill: 'none', stroke: '#b45309', vectorEffect: 'non-scaling-stroke' })))
        }))
    }

    // 滚动时只缓存当前页及相邻页。预取不记入人工复核进度。
    function PageReader({ item, request, run, back, busy, report, openRecognitionSettings }) {
      const { path, revision, args, reviewPages } = item
      const pages = reviewPages || Array.from({ length:item.pages }, (_, i) => i+1)
      const [page, activate] = useState(item.page)
      const [single, setSingle] = useState(false)
      const [zoom, scale] = useState(100)
      const [frames, setFrames] = useState({ [item.page]:item })
      const [record, update] = useState({})
      const [saving, save] = useState(false)
      const [refresh, retry] = useState(0)
      const viewport = useRef()
      const pending = useRef(page)
      const index = pages.indexOf(page)
      const frame = frames[page]
      const disabled = busy || saving || !frame?.image
      function move(n) {
        if (!pages.includes(n)) return
        pending.current = n
        if (n === page) position()
        else activate(n)
      }
      function position() {
        const view = viewport.current
        const target = view?.querySelector('[data-page="' + pending.current + '"]')
        if (target) { view.scrollTop = target.offsetTop; pending.current = null }
      }
      useEffect(position, [page, single, zoom])
      function scroll() {
        if (single || pending.current) return
        const view = viewport.current
        let lo = 0, hi = pages.length - 1
        const y = view.scrollTop + view.clientHeight * .35
        while (lo < hi) {
          const mid = Math.ceil((lo + hi) / 2)
          if (view.children[mid].offsetTop <= y) lo = mid
          else hi = mid - 1
        }
        activate(pages[lo])
      }
      useEffect(() => {
        const ctl = new AbortController()
        const wanted = (single ? [page] : [page,pages[index+1],pages[index-1]]).filter(Boolean)
        const cache = Object.fromEntries(wanted.filter(n => frames[n]?.image).map(n => [n,frames[n]]))
        setFrames(cache)
        async function load() {
          for (const n of wanted) {
            if (cache[n]) continue
            let data
            try {
              data = await request(reviewPages ? 'review' : 'render', { path, revision, page:n, id:args.id }, undefined, ctl.signal)
              if (data.page !== n || data.revision !== revision || !data.image) throw new Error('页图或版本已变化')
            } catch (e) { data = { error:e.message || '无法读取此页' } }
            if (ctl.signal.aborted) return
            setFrames(old => ({ ...old, [n]:data }))
          }
        }
        load()
        return () => ctl.abort()
      }, [page, single, refresh])
      async function mark(mode) {
        save(true)
        try {
          const next = await request('reviewMarks', { mode, path, revision, page, jobId:args.id })
          update(next)
          const target = pages.slice(index+1).concat(pages.slice(0,index)).find(n => next.marks[n] !== '确认')
          if (target) move(target)
        } catch (error) { report(error.message || '复核进度保存失败') }
        finally { save(false) }
      }
      useEffect(() => {
        if (!reviewPages || !frame?.image) return
        let stale = false
        request('reviewMarks', { mode:'查看', path, revision, page, jobId:args.id }).then(next => {
          if (!stale) update(next)
        }).catch(e => { if (!stale) report(e.message) })
        return () => { stale = true }
      }, [page, !!frame?.image])
      function keys(e) {
        if (['INPUT','SELECT','TEXTAREA'].includes(e.target.tagName) || e.ctrlKey || e.metaKey || e.altKey) return
        if (e.key === 'Escape' && !busy && !saving) back()
        if (['ArrowLeft','ArrowRight'].includes(e.key) && !saving) { e.preventDefault(); move(pages[index + (e.key === 'ArrowRight' ? 1 : -1)]) }
      }
      const label = { transcript:'VLM 纯文字转录', vision:'AI 识别', scan:'扫描页', native:'文字层', mixed:'图文混排', table:'原生表格' }[frame?.source]
      return h('section', { className:'wk-reader' + (reviewPages ? ' wk-review' : ''), onKeyDown:keys },
        h('header', {className:'wk-bar'}, button('返回', back, busy || saving), h('strong', {title:path}, directoryName(path)),
          reviewPages ? h('span', {role:'status'}, '第 ' + page + ' 页 · 复核项 ' + (index+1) + ' / ' + pages.length,
            ' · ', { 查看:'已查看', 跳过:'已跳过', 确认:'已确认' }[record.marks?.[page]] || '未查看') :
            h('div', {className:'wk-tools'}, /[.]pdf$/i.test(path) && button('预览原件', () => run('original',{path,revision}),busy),
              button('识别文字', () => run('kb_read',{path,revision,page}),busy))),
        h('div', {className:'kb-actions wk-turn'},
          pages.length > 1 && h('div', {className:'wk-segments'}, ['连续滚动','单页'].map((name,i) => h('button',{key:name,type:'button','aria-pressed':single === !!i,
            onClick:() => { if (single !== !!i) { pending.current = page; setSingle(!!i) } }},name))),
          (single || reviewPages && pages.length > 1) && button(reviewPages ? '上一待复核页':'上一页', () => move(pages[index-1]), saving || !index),
          reviewPages ? pages.length > 1 && h('select', { 'aria-label':'跳至待复核页', value:page, disabled:saving, onChange:e => move(Number(e.target.value)) },
            pages.map(n => h('option',{key:n,value:n},'第 ' + n + ' 页'))) :
            h('label',null,h('input',{key:page, type:'number',min:1,max:item.pages,defaultValue:page,'aria-label':'输入页码并回车',
              onKeyDown:e => { if (e.key === 'Enter' && e.currentTarget.reportValidity()) move(Number(e.currentTarget.value)) }}), ' / ', item.pages),
          (single || reviewPages && pages.length > 1) && button(reviewPages ? '下一待复核页':'下一页', () => move(pages[index+1]), saving || index === pages.length-1),
          button('缩小', () => scale(zoom-25),zoom <= 50), button('适应宽度', () => scale(100)), button('放大', () => scale(zoom+25),zoom >= 300),zoom+'%'),
        h('div', { className:reviewPages ? 'wk-compare' : '' },
          h('div',{className:'wk-scan' + (pages.length <= 3 ? ' wk-scan-short' : ''),ref:viewport,tabIndex:0,autoFocus:true,'aria-label':'原页阅读区',onScroll:scroll},
            (single ? [page] : pages).map(n => {
              const data = frames[n]
              return h('figure',{ key:n,'data-page':n,style:{width:zoom+'%'}},
                data?.image ? h('img',{src:'data:image/png;base64,'+data.image,alt:path+' · 第 '+n+' 页',
                  onLoad:e => { const img = e.currentTarget; img.parentNode.style.aspectRatio = img.naturalWidth + '/' + img.naturalHeight }}) :
                  data?.error ? h('div',{role:'alert'},data.error,button('重新加载', () => retry(v => v+1))) : h('small',null,'第 '+n+' 页 · 载入中'))
            })),
          reviewPages && h('aside',null,
            h('strong',null,label || '核对原页'), h('p',null,frame?.issue || '请核对原文和识别结果'),
            h('div',{className:'kb-actions'}, h('button',{type:'button',className:'wk-primary',onClick:() => mark('确认'),disabled},'确认此页'),
              button('跳过',() => mark('跳过'),disabled)),
            h('small',null,'确认只记录核对进度，不修改原件或索引。'),
            frame?.image && h(SuspectDetails,{...frame,key:page}),
            h('div',{className:'kb-actions'}, frame?.localPDF && button('重新识别此页',() => run('retryPDF',{ id:args.id,path,page }),disabled),
              /[.]pdf$/i.test(path) && button('VLM 转录此页', () => run('retryPDF', {id:args.id,path,page,transcript:true}), disabled),
              /[.]pdf$/i.test(path) && item.pages > 1 && button('VLM 全文转录', () => run('retryPDF', {id:args.id,path,transcript:true}), disabled),
              button('文字识别设置',() => openRecognitionSettings(page),busy || saving)),
            /[.]pdf$/i.test(path) && h('small', null, '表格或表单识别有误时，可改用纯文字转录。全文会发送整份文档的非空白页图。'),
            h('pre',null,frame?.text || '暂无识别文字'))))
    }
