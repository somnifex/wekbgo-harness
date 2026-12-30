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
    function PageReader({ item, request, run, back, busy, report, saveCorrection, openRecognitionSettings }) {
      const { path, revision, args, reviewPages } = item
      const pages = reviewPages || Array.from({ length:item.pages }, (_, i) => i+1)
      const [page, activate] = useState(item.page)
      const [single, setSingle] = useState(!!reviewPages)
      const [editing, edit] = useState(false)
      const [notice, notify] = useState('')
      const sequence = useRef(0)
      const jobId = item.reviewJobId || args.id
      const [zoom, scale] = useState(100)
      const [frames, setFrames] = useState({ [item.page]:item })
      const [record, update] = useState({})
      const [saving, save] = useState(false)
      const [refresh, retry] = useState(0)
      const viewport = useRef()
      const pending = useRef(page)
      const index = pages.indexOf(page)
      const frame = frames[page]
      const locked = busy || saving || editing
      const disabled = locked || !frame?.image
      const state = record.marks?.[page]
      const {confirmed,pending:remaining,skipped} = reviewQueue(pages,record)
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
        if (locked || single || pending.current) return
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
        sequence.current++
        save(true)
        try {
          const next = await request('reviewMarks', { mode, path, revision, page, jobId })
          update(next)
          if (mode==='撤销') return
          const queue = reviewQueue(pages.slice(index+1).concat(pages.slice(0,index)),next)
          if (queue.pending.length) { move(queue.pending[0]); viewport.current?.focus({preventScroll:true}) }
        } catch (error) { report(error.message || '复核进度保存失败') }
        finally { save(false) }
      }
      async function correct(content) {
        save(true)
        try {
          await saveCorrection({path,revision,page,jobId:args.id,previous:frame.text || '',content})
          setFrames(old=>({...old,[page]:{...frame,text:content,source:'manual',editable:false,suspects:[],issue:''}}))
          edit(false)
          notify('第 '+page+' 页已保存并索引')
          await mark('确认')
        } finally { save(false) }
      }
      useEffect(() => {
        if (!reviewPages || !frame?.image) return
        const token = ++sequence.current
        request('reviewMarks', { mode:'查看', path, revision, page, jobId }).then(next => {
          if (token===sequence.current) update(next)
        }).catch(e => { if (token===sequence.current) report(e.message) })
        return () => { sequence.current++ }
      }, [page, !!frame?.image])
      function keys(e) {
        if (locked || ['INPUT','SELECT','TEXTAREA'].includes(e.target.tagName) || e.ctrlKey || e.metaKey || e.altKey) return
        if (e.key === 'Escape' && !busy && !saving) back()
        if (['ArrowLeft','ArrowRight'].includes(e.key) && !saving) { e.preventDefault(); move(pages[index + (e.key === 'ArrowRight' ? 1 : -1)]) }
      }
      const label = { manual:'人工校正', transcript:'VLM 纯文字转录', vision:'AI 识别', scan:'扫描页', native:'文字层', mixed:'图文混排', table:'原生表格' }[frame?.source]
      return h('section', { className:'wk-reader' + (reviewPages ? ' wk-review' : ''), onKeyDown:keys },
        h('header', {className:'wk-bar'}, button('返回', back, locked), h('strong', {title:path}, directoryName(path)),
          reviewPages ? h('span', {role:'status'}, '第 ' + page + ' 页 · 复核项 ' + (index+1) + ' / ' + pages.length,
            ' · ', reviewLabel(state)) :
            h('div', {className:'wk-tools'}, /[.]pdf$/i.test(path) && button('预览原件', () => run('original',{path,revision}),busy),
              button('识别文字', () => run('kb_read',{path,revision,page}),busy))),
        h('div', {className:'kb-actions wk-turn'},
          pages.length > 1 && h('div', {className:'wk-segments'}, ['连续滚动','单页'].map((name,i) => h('button',{key:name,type:'button','aria-pressed':single === !!i,disabled:locked,
            onClick:() => { if (single !== !!i) { pending.current = page; setSingle(!!i) } }},name))),
          (reviewPages ? pages.length>1 : single) && button(reviewPages ? '上一待复核页':'上一页', () => move(pages[index-1]), locked || !index),
          reviewPages ? pages.length > 1 && h('select', { 'aria-label':'跳至待复核页', value:page, disabled:locked, onChange:e => move(Number(e.target.value)) },
            pages.map(n => h('option',{key:n,value:n},'第 ' + n + ' 页 · '+reviewLabel(record.marks?.[n])))) :
            h('label',null,h('input',{key:page, type:'number',min:1,max:item.pages,defaultValue:page,'aria-label':'输入页码并回车',
              onKeyDown:e => { if (e.key === 'Enter' && e.currentTarget.reportValidity()) move(Number(e.currentTarget.value)) }}), ' / ', item.pages),
          (reviewPages ? pages.length>1 : single) && button(reviewPages ? '下一待复核页':'下一页', () => move(pages[index+1]), locked || index === pages.length-1),
          h('div',{className:'wk-tools'},tool('ZoomOut','缩小',()=>scale(zoom-25),zoom<=50),
            h('button',{type:'button','aria-label':'适应宽度',title:'适应宽度',onClick:()=>scale(100)},zoom+'%'),tool('ZoomIn','放大',()=>scale(zoom+25),zoom>=300)),
          reviewPages && pages.length>1 && h('span',{className:'wk-tally'},'已确认 '+confirmed+' · 跳过 '+skipped.length+' · 待核对 '+remaining.length)),
        h('div', { className:reviewPages ? 'wk-compare' : '' },
          h('div',{className:'wk-scan' + (pages.length <= 3 ? ' wk-scan-short' : ''),ref:viewport,tabIndex:0,autoFocus:!args.box,'aria-label':'原页阅读区',onScroll:scroll},
            (single ? [page] : pages).map(n => {
              const data = frames[n]
              return h('figure',{ key:n,'data-page':n,style:{width:zoom+'%',position:'relative'}},
                n === args.page && args.box && h(FigureBox,{box:args.box}),
                data?.image ? h('img',{src:'data:image/png;base64,'+data.image,alt:path+' · 第 '+n+' 页',
                  onLoad:e => { const img = e.currentTarget; img.parentNode.style.aspectRatio = img.naturalWidth + '/' + img.naturalHeight }}) :
                  data?.error ? h('div',{role:'alert'},data.error,button('重新加载', () => retry(v => v+1))) : h('small',null,'第 '+n+' 页 · 载入中'))
            })),
          reviewPages && h('aside',{key:page},
            h('div',{className:'wk-bar'},h('strong',null,frame?.source==='manual'?'正文':'识别文字'),h('span',{className:'wk-kind'},label || '原页')),
            frame?.issue && h('p',{className:'wk-issue'},frame.issue),
            frame?.image && h(SuspectDetails,{...frame,key:page}),
            editing ? h(CorrectionEditor,{label:'校正正文',initial:frame.text || '',limit:20000,allowSame:true,save:correct,cancel:()=>edit(false),saving}) :
              h('pre',{className:'wk-recognized'},frame?.text || '暂无识别文字'),
            !editing && h('div',{className:'wk-decision'},
              notice && h('output',null,notice),
              h('div',{className:'kb-actions'},
                frame?.editable && h('button',{type:'button',className:'wk-primary',disabled,onClick:()=>{
                  pending.current=page; setSingle(true); notify(''); edit(true)
                }},icon('Pencil',15),frame.text?'校正正文':'录入正文'),
                state!=='确认' && h('button',{type:'button',onClick:()=>{notify('');mark('确认')},disabled,title:'只记录核对进度'},'标记已核对'),
                state!=='确认' && state!=='跳过' && button('跳过',()=>{notify('');mark('跳过')},disabled),
                (state==='跳过' || state==='确认' && frame?.source!=='manual') && button(state==='跳过'?'撤销跳过':'撤销确认',()=>{notify('');mark('撤销')},disabled)),
              !remaining.length && h('div',{className:'wk-bar'},h('strong',{role:'status'},skipped.length?'已跳过 '+skipped.length+' 页':'本次核对完成'),
                skipped.some(n=>n!==page) ? button('查看已跳过页',()=>move(skipped.find(n=>n!==page)),disabled) : button('返回清单',back,locked))),
            !editing && h('details',{className:'wk-retry'},h('summary',null,'重新识别与设置'),
              h('div',{className:'kb-actions'}, frame?.localPDF && button('重新识别此页',() => run('retryPDF',{ id:args.id,path,page }),disabled),
                /[.]pdf$/i.test(path) && button('VLM 转录此页', () => run('retryPDF', {id:args.id,path,page,transcript:true}), disabled),
                /[.]pdf$/i.test(path) && item.pages > 1 && button('VLM 全文转录', () => run('retryPDF', {id:args.id,path,transcript:true}), disabled),
                button('文字识别设置',() => openRecognitionSettings(page),locked))))))
    }
