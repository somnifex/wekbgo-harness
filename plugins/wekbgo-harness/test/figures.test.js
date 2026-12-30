import test from 'node:test'
import assert from 'node:assert/strict'
import { createVisionRuntime } from '../lib/visionRequest.js'
import { figureImport } from '../lib/figureUnderstanding.js'

function fixture(count, figures = [], adjust = value => value) {
  const image = Buffer.from('89504e470d0a1a0a' + '00'.repeat(24),'hex').toString('base64')
  const args = {path:'样张.pdf',revision:'sample'}
  const pages = Array.from({length:count},(_,i)=>i+1)
  const selected = {...args,pages,model:'sample',provider:'test'}
  const info = {reasons:Object.fromEntries(pages.map(p=>[p,p===3?'vector':'scan']))}
  const cache = new Map(), calls = []
  const checkpoint = {load:key=>cache.get(key),put:(key,value)=>cache.set(key,value)}
  const control = new AbortController()
  const host = {attachments:{saveImage:item=>item},llm:{async *stream({messages}) {
    const content=messages[0].content
    const schema=JSON.parse(content[0].text.split('按模板填写 ')[1])
    const inputs=content.slice(1).filter(x=>x.type==='text').map(x=>JSON.parse(x.text))
    calls.push(inputs.map(x=>x.id ?? x.page))
    const output = schema.pages ? {pages:inputs.map(({page})=>({page,text:'正文 '+page,review:false,figures:[]})).reverse()}
      : {figures:inputs.map(({id})=>({id,description:'流量 '+id,review:false,text:''})).reverse()}
    const value=adjust({binding:schema.binding,...output},calls.length)
    yield {type:'text-delta',text:typeof value==='string' ? value : JSON.stringify(value)}
    yield {type:'finish',reason:{kind:'stop'}}
  }}}
  let prepared
  async function run(op,data) {
    if (op==='kb_preview') return {...data,image}
    if (data.mode==='prepare') { prepared=data; return {...args,figures} }
    return {...args,image,figure:figures.find(f=>f.id===data.figure)}
  }
  return {calls,control,selected,host,prepared:()=>prepared,execute:(extra={},config={})=>figureImport(host,{recognitionQuality:'fast',visionConcurrency:1,visionRetries:1,...config},{...args,...extra},{...info,target:figures.find(f=>f.id===extra.figure)},selected,control.signal,run,checkpoint,()=>{})}
}
const photos=Array.from({length:7},(_,i)=>({id:'p1-f'+i,page:1,asset:'image'+i,kind:i===5?'chart':'photo'}))

test('长文档无累计调用上限，按编号关联乱序响应，复杂页面或图表单独处理',async()=>{
  const f=fixture(85,photos)
  const report=await f.execute()
  assert.equal(f.prepared().pages.length,85)
  assert.equal(f.prepared().pages[1].text,'正文 2')
  assert.deepEqual(f.calls.slice(0,3),[[1,2],[3],[4,5]])
  assert.ok(f.calls.slice(0,-4).every(batch=>batch.length<=2))
  assert.deepEqual(f.calls.slice(-4).map(b=>b.length),[4,1,1,1])
  assert.ok(report.descriptions.every(row=>row.description==='流量 '+row.id))
  f.calls.length=0
  await f.execute()
  assert.equal(f.calls.length,0)
})

test('一张描述缺失仅重试该图，错绑结果隔离，非法图框标记复核并保留正文',async()=>{
  const f=fixture(1,photos.slice(0,3),(value,n)=>{
    if(n===1) value.pages[0].figures=[{id:'F01',box:[0,1,-1,2],caption:'',review:false}]
    if(n===2) value.figures.pop()
    if(n===3) value.binding='unrelated'
    return value
  })
  const report=await f.execute()
  assert.deepEqual(f.calls.at(-1),['p1-f0'])
  assert.deepEqual(report.descriptions.map(r=>r.status),['failed','ready','ready'])
  assert.equal(f.prepared().pages[0].text,'正文 1')
  assert.match(f.prepared().pages[0].figureIssue,/坐标/)
  assert.equal(f.prepared().pages[0].review,false)
  assert.deepEqual(f.prepared().pages[0].figures,[])
})

test('同批失败图片各自保留重试次数，前一项耗尽时不影响后续图片',async()=>{
  const ids=photos.slice(0,3)
  const f=fixture(0,ids,(value,n)=>{
    if(n===1) value.figures=[]
    if(n>=2 && value.figures?.some(figure=>figure.id===ids[0].id)) value.figures=value.figures.filter(figure=>figure.id!==ids[0].id)
    return value
  })
  const report=await f.execute({}, {visionRetries:2})
  assert.equal(f.calls.length,5)
  assert.deepEqual(f.calls,[ids.map(f=>f.id),[ids[0].id],[ids[0].id],[ids[1].id],[ids[2].id]])
  assert.deepEqual(report.descriptions.map(row=>row.status),['failed','ready','ready'])
})

test('批次输出截断后拆分重试，单项仍截断保留复核并继续其他页面',async()=>{
  const f=fixture(4,[],(value,n)=>{
    if(n===1 || value.pages?.[0]?.page===2) throw Object.assign(new Error('视觉模型输出不完整'),{code:'OUTPUT_LIMIT'})
    return value
  })
  await f.execute()
  const pages=f.prepared().pages
  assert.equal(pages.length,4)
  assert.equal(pages[0].text,'正文 1')
  assert.equal(pages[1].review,true)
  assert.equal(pages[3].text,'正文 4')
})

test('鉴权错误保留失败，立即结束任务且不拆分重发',async()=>{
  const f=fixture(4,[],()=>{throw Object.assign(new Error('视觉模型请求失败（HTTP 401）'),{code:'AUTHENTICATION'})})
  await assert.rejects(f.execute(),{code:'AUTHENTICATION'})
  assert.equal(f.calls.length,1)
})

test('关闭自动重试时不额外发送无效内容，保留图片失败原因',async()=>{
  const f=fixture(0,photos.slice(0,1),value=>({...value,binding:'wrong'}))
  const result=await f.execute({}, {visionRetries:0})
  assert.equal(f.calls.length,1)
  assert.equal(result.descriptions[0].status,'failed')
  assert.match(result.descriptions[0].issue,/请求编号或结果列表不匹配/)
})

test('未知宿主错误停止任务，不能作为模型内容错误吞掉',async()=>{
  const f=fixture(2,[],()=>{throw new Error('宿主连接已关闭')})
  await assert.rejects(f.execute(),/宿主连接已关闭/)
  assert.equal(f.calls.length,1)
})

test('明确重新理解可处理待复核图片，独立图片转录单独校验',async()=>{
  const f=fixture(0,[{...photos[0],kind:'original',status:'review'}],result=>{
    result.figures[0].text='[无法辨认]'
    return result
  })
  assert.equal((await f.execute()).descriptions.length,0)
  const result=await f.execute({supplement:true,figure:photos[0].id})
  assert.equal(result.descriptions[0].status,'review')
})

test('本地回退和取消均不外发，版本不一致须重新确认',async()=>{
  const f=fixture(2,photos)
  f.selected.revision='changed'
  await assert.rejects(f.execute(),/确认识别范围/)
  f.selected.localOnly=true
  f.selected.nativeOnly=false
  await f.execute()
  assert.equal(f.prepared().nativeOnly,false)
  f.selected.localOnly=false
  f.selected.revision='sample'
  f.control.abort()
  await assert.rejects(f.execute(),{name:'AbortError'})
  assert.equal(f.calls.length,0)
})

test('尺寸中的英寸符号可无损恢复，格式损坏仍拒绝',async()=>{
  const dims='标注为23\'-0"，细分13\'-0"和10\'-0"。'
  const f=fixture(0,photos.slice(0,1),value=>JSON.stringify(value).replace('流量 p1-f0',dims))
  const report=await f.execute()
  assert.equal(report.descriptions[0].description,dims)
  assert.equal(f.calls.length,1)
  const malformed=fixture(0,photos.slice(0,1),()=>'{"binding":')
  assert.match((await malformed.execute()).descriptions[0].issue,/格式错误/)
})

test('同一张图的网络与内容重试合计不超过设置，计数涵盖两种重试',async()=>{
  const f=fixture(0,photos.slice(0,1),(value,n)=>{
    if(n===1) throw Object.assign(new Error('瞬时故障'),{code:'TRANSPORT'})
    return {...value,figures:[]}
  })
  f.host.visionRuntime=createVisionRuntime({visionRetries:2})
  const report=await f.execute({},{visionRetries:2})
  assert.equal(report.descriptions[0].status,'failed')
  assert.equal(f.calls.length,3)
  assert.equal(f.host.visionRuntime.snapshot().retries,2)
})

test('单图重试拒绝额外页、失效标识和缺失裁图',async()=>{
  const args={supplement:true,figure:photos[0].id}
  for(const f of [fixture(1,photos),fixture(0,[]),fixture(0,[{...photos[0],asset:''}])]) {
    await assert.rejects(f.execute(args),/确认识别范围|版本已变化/)
    assert.equal(f.calls.length,0)
  }
})

test('瞬时网络故障耗尽重试后只隔离当前结果，其他图片仍可保存',async()=>{
  const f=fixture(0,photos.slice(4,6),(value,n)=>{
    if(n===1) throw Object.assign(new Error('断开'),{code:'TRANSPORT'})
    return value
  })
  f.host.visionRuntime=createVisionRuntime({visionRetries:0})
  const report=await f.execute({},{visionRetries:0})
  assert.deepEqual(report.descriptions.map(row=>row.status),['failed','ready'])
  assert.match(report.descriptions[0].issue,/连接失败/)
})

test('复杂图描述超长只重试对应图片，仍超长时明确原因并禁止截断入库',async()=>{
  for (const repeat of [true,false]) {
    const f=fixture(0,photos.slice(0,2),(value,n)=>{
      if (n===1 || repeat) value.figures.find(x=>x.id===photos[0].id).description='节点'.repeat(1100)
      return value
    })
    const {descriptions}=await f.execute()
    assert.deepEqual(f.calls,[['p1-f0','p1-f1'],['p1-f0']])
    assert.equal(descriptions[1].status,'ready')
    assert.equal(descriptions[0].status,repeat?'failed':'ready')
    if (repeat) {
      assert.match(descriptions[0].issue,/描述过长/)
      assert.equal(descriptions[0].description,undefined)
    }
  }
})

test('仅图注的结果单独补充画面细节，已经理解的图片不重发',async()=>{
  const images=[{...photos[0],caption:'Figure 5. Tank roof'},photos[1]]
  const f=fixture(0,images,(value,n)=>{
    const item=value.figures.find(row=>row.id===images[0].id)
    if(item) item.description=n===1 ? '图注：Tank roof。' : '罐顶右侧有圆孔，黄色卷尺横跨孔口。'
    return value
  })
  const result=await f.execute()
  assert.deepEqual(f.calls,[['p1-f0','p1-f1'],['p1-f0']])
  assert.match(result.descriptions[0].description,/卷尺/)
  assert.equal(result.descriptions[0].status,'ready')
  await f.execute()
  assert.equal(f.calls.length,2)
})

test('只列折线图坐标轴不能标为已理解，正常走势可直接入库',async()=>{
  for(const [description,status] of [['蓝色折线展示压力随时间变化，横轴为时间，纵轴为压力。','review'],['蓝色折线先升后降，1 秒时达到峰值约 30 kPa。','ready'],['图1','review']]) {
    const f=fixture(0,[{...photos[5],caption:'图1'}],value=>{value.figures[0].description=description;return value})
    const result=await f.execute({},{visionRetries:0})
    assert.equal(f.calls.length,1)
    assert.equal(result.descriptions[0].status,status)
    if(status==='review') assert.match(result.descriptions[0].issue,/画面细节/)
  }
})
