    class GalleryBoundary extends Component {
      state = { failed:false }
      static getDerivedStateFromError() { return { failed:true } }
      render() {
        return this.state.failed ? h('div',{className:'wk-reader'},button('返回',this.props.back),
          h('p',{role:'alert'},'无法显示图片列表，请返回后重新打开或预览原件。')) : this.props.children
      }
    }
    function FigureBox({box:[left,top,right,bottom]}) {
      return h('span',{style:{position:'absolute',pointerEvents:'none',outline:'3px solid #15836d',background:'#21c29d17',
        left:left*100+'%',top:top*100+'%',width:(right-left)*100+'%',height:(bottom-top)*100+'%'}})
    }
    function FigureGallery({item,request,run,back,busy,saveCorrection,select}) {
      const {path,revision,args} = item
      const figures = (item.figures || []).map((figure,index)=>{
        const id = typeof figure?.id === 'string' ? figure.id.trim() : ''
        const asset = id && typeof figure.asset === 'string' ? figure.asset.trim() : ''
        const page = Number.isSafeInteger(figure?.page) && figure.page > 0 ? figure.page : null
        const status = asset ? figure.status || 'pending' : ['failed','review'].includes(figure?.status) ? figure.status : 'detected'
        return {...figure, id, page, asset, status, key:id || 'row-'+index, number:id.split('-f')[1] || index+1}
      })
      const pending = figures.filter(f=>f.status!=='ready')
      const filtered = args.unresolved && !!pending.length
      const rows = filtered ? pending : figures
      const current = rows.find(row=>row.key===args.focus) || rows[0]
      const at = rows.indexOf(current)
      const [preview,show] = useState(null)
      const [original,compare] = useState(null)
      const [large,zoom] = useState(false)
      const [editing,edit] = useState(false)
      const [saving,save] = useState(false)
      const [notice,notify] = useState('')
      const locked = busy || editing || saving
      const pdf = /[.]pdf$/i.test(path) && !!current?.page
      useEffect(()=>{
        show(null)
        if (!current?.asset || current.status==='detected') return
        const controller = new AbortController()
        request('figureImage',{path,revision,figure:current.id},undefined,controller.signal)
          .then(data=>{
            if (controller.signal.aborted) return
            if (data.figure?.id!==current.id || data.figure.asset!==current.asset || !data.image) throw new Error('裁图已更新')
            show({id:current.id,url:'data:image/png;base64,'+data.image})
          }).catch(()=>{if (!controller.signal.aborted) show({id:current.id,error:true})})
        return ()=>controller.abort()
      },[current?.id,current?.asset,revision,path])
      useEffect(()=>{
        if (!original?.loading || !pdf) return
        const controller = new AbortController()
        request('render',{path,revision,page:current.page},undefined,controller.signal).then(data=>{
          if (!controller.signal.aborted) compare({url:'data:image/png;base64,'+data.image})
        }).catch(()=>{if (!controller.signal.aborted) compare({error:true})})
        return ()=>controller.abort()
      },[original?.loading,current?.key])
      const labels = {ready:'已理解',failed:'处理失败',pending:'等待理解',review:'待复核',detected:'仅检测到位置'}
      const location = row=>row.page ? '第 '+row.page+' 页' : '页码未知'
      const url = current?.asset && preview?.id===current.id && preview.url
      function pick(f,unresolved=filtered) {
        if (!f || locked) return
        compare(null); zoom(false); notify('')
        select({...item,args:{...args,focus:f.key,unresolved}})
      }
      async function correct(content) {
        save(true)
        try {
          await saveCorrection({path,revision,page:current.page,figure:current.id,asset:current.asset,status:current.status,previous:current.description || '',content})
          const updated = figures.map(f=>f!==current?f:{...f,description:content,status:'ready',manual:true,model:'',issue:''})
          const next = filtered && rows.length>1 ? rows[(at+1)%rows.length] : null
          select({...item,figures:updated,args:{...args,unresolved:!!next,focus:next?.key || current.key}})
          notify(filtered && !next?'图片描述已全部处理':'第 '+current.page+' 页图片描述已保存并索引')
          compare(null); zoom(false); edit(false)
        } finally { save(false) }
      }
      function move(event) {
        if (locked || ['SELECT','TEXTAREA','INPUT'].includes(event.target.tagName) || event.altKey || event.ctrlKey || event.metaKey) return
        const step = event.key === 'ArrowLeft' ? -1 : event.key === 'ArrowRight' ? 1 : 0
        if (step && rows[at+step]) { event.preventDefault(); pick(rows[at+step]) }
        if (event.key==='Escape') back()
      }
      const box = [current?.crop,current?.box].find(value=>Array.isArray(value) && value.length===4 && value.every(Number.isFinite) && value[0]>=0 && value[1]>=0 && value[2]<=1 && value[3]<=1 && value[0]<value[2] && value[1]<value[3])
      const image = original ? original.url : url
      return h('div',{className:'wk-reader wk-gallery',onKeyDown:move},
        h('header',{className:'wk-bar'},button('返回',back,locked),h('strong',{title:path},directoryName(path)),
          pending.length>0 && figures.length>1 && h('div',{className:'wk-segments'},
            h('button',{type:'button','aria-pressed':!filtered,disabled:locked,onClick:()=>pick(current,false)},'全部 '+figures.length),
            h('button',{type:'button','aria-pressed':!!filtered,disabled:locked,onClick:()=>pick(pending.includes(current)?current:pending[0],true)},'待处理 '+pending.length)),
          rows.length>1 && h('div',{className:'wk-tools'},
            tool('ChevronLeft','上一张',()=>pick(rows[at-1]),locked || at===0),
            h('span',{'aria-live':'polite'},(at+1)+' / '+rows.length),
            tool('ChevronRight','下一张',()=>pick(rows[at+1]),locked || at===rows.length-1))),
        notice && h('output',null,notice),
        !current ? h('div',{className:'wk-empty'},icon('Images',28),'暂无图片') :
        h('div',{className:'wk-gallery-body',key:current.key},
          h('section',{className:'wk-gallery-preview'},h('div',{className:'wk-image-stage'},image ? h('button',{type:'button',className:large?'is-large':'',
            'aria-label':large?'适应窗口':'放大图片','aria-pressed':large,onClick:()=>zoom(!large)},
            h('span',{className:'wk-crop'},h('img',{alt:original?'第 '+current.page+' 页原图':current.caption || '文档插图',src:image}),
              original && box && h(FigureBox,{box}))) :
            h('p',{role:'status'},original?.error?'原页不可用':original?.loading?'正在加载原页…':current.status==='detected'?'尚未生成裁图':!current.asset || preview?.error ? '图片不可用':'正在加载图片…')),
            h('div',{className:'kb-actions'},
              pdf && button(original?(url?'查看裁图':'收起原页'):'对照原页',()=>{zoom(false);compare(original?null:{loading:true})}),
              pdf && !editing && button('定位原页',()=>run('render',{path,revision,page:current.page,box},current.key),locked),
              url && h('a',{href:url,download:current.id+'.png'},icon('Download',15),'保存图片'))),
          h('aside',null,
            rows.length>1 ? h('select',{'aria-label':'选择插图',value:current.key,disabled:locked,onChange:event=>pick(rows[event.currentTarget.selectedIndex])},
              rows.map(row=>h('option',{key:row.key,value:row.key},location(row)+' · '+(row.anchor || '图片 '+row.number)+' · '+(row.manual?'人工校正':labels[row.status])))) : h('small',null,location(current)),
            current.caption && h('h3',null,current.caption),
            h('div',{className:'wk-bar'},h('strong',null,current.manual || !current.description?'图片描述':'AI 图片描述'),h('span',{className:'wk-kind'},current.manual?'人工校正':labels[current.status])),
            current.issue && h('p',{role:'status',className:'wk-issue'},current.issue),
            current.status==='detected' && h('p',null,'如需裁图和描述，请在智能解析中开启“图片分离与智能理解”，再从文档菜单选择“补充图片理解”。'),
            editing ? h(CorrectionEditor,{label:'图片描述',initial:current.description || '',limit:2000,allowSame:current.status!=='ready',save:correct,cancel:()=>edit(false),saving}) :
              h('div',null,current.description && h('p',null,current.description),
                h('div',{className:'kb-actions'},
                  h('button',{type:'button',className:'wk-primary',disabled:locked || !url || !current.page,onClick:()=>{notify('');edit(true)}},icon('Pencil',15),current.description?'编辑描述':'补写描述'),
                  filtered && at<rows.length-1 && button('跳过',()=>pick(rows[at+1]),locked),
                  button('重新理解',()=>run('kb_import',{path,revision,supplement:true,figure:current.id}),locked || !url))),
            current.context && h('section',{className:'wk-figure-context'},h('h3',null,'关联正文'),h('p',null,current.context)))))
    }
    function ChatFigure({code,streaming,sessionId}) {
      const [item,setItem] = useState(null)
      const [large,zoom] = useState(false)
      useEffect(()=>{
        setItem(null)
        if (streaming || !sessionId) return
        const controller = new AbortController()
        settingsRequest('chatFigure',{sessionId,ref:code.trim()},controller.signal).then(setItem).catch(()=>{if (!controller.signal.aborted) setItem({error:true})})
        return ()=>controller.abort()
      },[sessionId,code,streaming])
      if (!item?.image) return h('small',null,item?.error?'图片来源已更新或未选择对应知识库':'正在读取知识库插图…')
      return h('figure',{style:{margin:'12px 0',overflow:'auto'}},
        h('img',{src:'data:image/png;base64,'+item.image,alt:item.figure.caption || '知识库插图',onClick:()=>zoom(!large),style:{maxWidth:large?'none':'100%',cursor:large?'zoom-out':'zoom-in'}}),
        h('figcaption',null,[item.figure.caption,item.path,'第 '+item.figure.page+' 页'].filter(Boolean).join(' · ')))
    }
