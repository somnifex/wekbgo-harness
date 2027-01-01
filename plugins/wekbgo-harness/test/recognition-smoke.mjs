// 在隔离的 DSH 中通过已安装插件的管理接口导入合成资料。
import assert from 'node:assert/strict'
import { createHash, randomUUID } from 'node:crypto'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as wait } from 'node:timers/promises'

export async function installVisionAdapter(ctx, anchor, { emptyOnCall } = {}) {
  const { LlmAdapter } = await import(anchor + '/dsh-llm/lib/index.js')
  const provider = 'test-vision', model = 'Qwen4-35B-A3B'
  const calls = []
  const key = process.env.WEKBGO_TEST_AI_KEY
  const signal = AbortSignal.timeout(process.env.WEKBGO_PDF_CORPUS ? 2300000 : 310000)
  if (key) {
    const credentials = ctx.get('credentials')
    const original = credentials.resolve.bind(credentials)
    credentials.resolve = async ref => ['WEKBGO_TEST_EMBED','WEKBGO_TEST_RANK','WEKBGO_TEST_VISION'].includes(ref) ? { value:key } : original(ref)
  }
  class Adapter extends LlmAdapter {
    async resolveModel(provider, id) { return { provider, id, name:id, inputModalities:['text','image'] } }
    async listModels() { return Promise.all((emptyOnCall ? [model, 'Sample-Vision'] : [model]).map(id => this.resolveModel(provider, id))) }
    async *stream(options) {
      if (emptyOnCall && JSON.stringify(options.messages).includes('查询压力曲线并附图')) {
        const result = options.messages.find(m => m.role === 'tool')
        const ref = JSON.stringify(result || '').match(/wekbgo-image\\+n([a-zA-Z0-9_-]+)/)?.[1]
        const block = result ? { type:'text', text:'压力随时间先升后降。\n\n```wekbgo-image\n'+ref+'\n```\n\n来源为设备检查资料。' }
          : { type:'tool-call', id:'figure-search', name:'kb_search', arguments:JSON.stringify({query:'压力',mode:'keyword'}) }
        yield {type:'block-start',index:0,blockType:block.type}
        if (result) yield {type:'text-delta',index:0,text:block.text}
        else yield {type:'tool-call-delta',index:0,id:block.id,name:block.name,argumentsDelta:block.arguments}
        yield {type:'block-end',index:0,block}
        yield {type:'finish',reason:{kind:result?'stop':'tool-calls'}}
        return
      }
      const blocks = options.messages[0].content
      const prompt = blocks.find(b => b.type === 'text').text
      if (emptyOnCall && prompt.includes('图片的颜色')) {
        assert.equal(options.model, 'Sample-Vision')
        yield {type:'block-start',index:0,blockType:'text'}
        yield {type:'text-delta',index:0,text:'blue'}
        yield {type:'block-end',index:0,block:{type:'text',text:'blue'}}
        yield {type:'finish',reason:{kind:'stop'}}
        return
      }
      assert.equal(options.model,model)
      if (prompt.includes('按模板填写 ')) {
        const schema = JSON.parse(prompt.split('按模板填写 ')[1])
        const pages = !!schema.pages
        const content = [], inputs = []
        for (const block of blocks) {
          if (block.type === 'text') {
            content.push(block)
            if (block.text !== prompt) inputs.push(JSON.parse(block.text))
          } else {
            assert.equal(block.type,'image')
            const {data} = await ctx.get('attachments').readImage(block.attachment,signal)
            const magic = Buffer.from(data).subarray(0,8).toString('hex')
            const type = magic === '89504e470d0a1a0a' ? 'image/png' : magic.startsWith('ffd8ff') ? 'image/jpeg' : ''
            assert.ok(type && type === block.attachment.mediaType)
            content.push({type:'image_url',image_url:{url:'data:'+type+';base64,'+Buffer.from(data).toString('base64')}})
          }
        }
        assert.ok(inputs.length > 0 && inputs.length <= (pages ? 2 : 4))
        calls.push(inputs.length)
        let text
        if (key) {
          const res=await fetch(process.env.WEKBGO_TEST_AI_URL+'/chat/completions',{method:'POST',signal,redirect:'error',headers:{'Content-Type':'application/json',authorization:'Bearer '+key},body:JSON.stringify({model,messages:[{role:'user',content}],max_tokens:options.maxTokens,temperature:0,enable_thinking:false})})
          assert.equal(res.status,200)
          text=(await res.json()).choices[0].message.content
        } else text=JSON.stringify({binding:schema.binding,...(pages ? {pages:inputs.map(({page})=>({page,text:'压力容器安全检查\n[[FIG:F01]]',figures:[{id:'F01',caption:'图1',box:[50,100,900,800],kind:'chart',review:false}],review:false}))} : {figures:inputs.map(({id})=>({id,description:'蓝色折线 A 先升后降。横轴为时间（秒），纵轴为压力（kPa）。压力从 0 秒时的约 10 kPa 升至 1 秒时的峰值约 30 kPa，随后下降，2 秒时约 20 kPa，3 秒时回到约 10 kPa。',text:'',review:false}))})})
        if (emptyOnCall && pages && process.env.WEKBGO_DIAGNOSTIC) {
          const value=JSON.parse(text)
          for (const row of value.pages) {
            row.figures[0].review=true
            row.figures.push({id:'F02',caption:'',box:[-1,0,2,3],review:false})
          }
          text=JSON.stringify(value)
        }
        yield {type:'block-start',index:0,blockType:'text'}
        yield {type:'text-delta',index:0,text}
        yield {type:'block-end',index:0,block:{type:'text',text}}
        yield {type:'finish',reason:{kind:'stop'}}
        return
      }
      const page = Number(prompt.match(/当前页码 (\d+)/)[1])
      calls.push(page)
      const { data } = await ctx.get('attachments').readImage(blocks.find(b => b.type === 'image').attachment,signal)
      assert.ok(data.length > 100)
      let text = JSON.stringify({ page, text:calls.length === emptyOnCall ? '' : '压力容器安全检查',review:page === 4 && calls.length === 2 || !!(emptyOnCall && process.env.WEKBGO_REVIEW_QUEUE && page===2),binding:prompt.split('binding=')[1] })
      if (key) {
        const content = [{type:'text',text:prompt},{type:'image_url',image_url:{url:'data:image/png;base64,'+Buffer.from(data).toString('base64')}}]
        const res = await fetch(process.env.WEKBGO_TEST_AI_URL+'/chat/completions', { method:'POST',signal,redirect:'error',
          headers:{'Content-Type':'application/json',authorization:'Bearer '+key},
          body:JSON.stringify({ model,messages:[{role:'user',content}],max_tokens:options.maxTokens,temperature:0,enable_thinking:false }) }).catch(error => {
            console.error('视觉请求失败',page,error.name,error.cause?.code)
            throw error
          })
        if (!res.ok) console.error('视觉服务 HTTP',res.status,'页码',page)
        assert.equal(res.status,200)
        const result = await res.json()
        text = result.choices[0].message.content
        console.log('视觉服务',res.status,model,'第',page,'页',result.usage?.total_tokens,'词元')
        assert.equal(result.choices[0].finish_reason,'stop')
        if (!process.env.WEKBGO_PUBLIC_PDF) assert.ok(text?.includes('压力容器安全检查'), '转录不符')
        if (result.usage) yield {type:'usage',usage:{inputTokens:result.usage.prompt_tokens,outputTokens:result.usage.completion_tokens}}
      }
      yield {type:'block-start',index:0,blockType:'text'}
      yield {type:'text-delta',index:0,text}
      yield {type:'block-end',index:0,block:{type:'text',text}}
      yield {type:'finish',reason:{kind:'stop'}}
    }
  }
  const llm = ctx.get('llm')
  const cleanup = llm.registerAdapter([provider],new Adapter())
  // 临时适配器没有宿主供应商登记，向测试档案的枚举结果添加这一项。
  const providers = llm.listProviders.bind(llm)
  llm.listProviders = () => [{ id:provider, name:'合成资料测试' },...providers()]
  return { cleanup, calls, model, key, signal }
}

export async function testRecognition(ctx, anchor, fixtures) {
  const { cleanup, calls, model, key, signal } = await installVisionAdapter(ctx, anchor)
  const handler = ctx.get('connection').createSharedFetchHandler('/api')
  let session
  async function call(op,args={},consent) {
    signal.throwIfAborted()
    const res = await handler.fetch(new Request('http://localhost/api/wekbgo-harness',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({op,args,session,consent})}),{principal:{kind:'owner'}})
    const value = await res.json()
    assert.equal(value.error,undefined,op+' '+value.error)
    if (value.targets) return call(op,args,value.token)
    return value.data ?? value
  }
  async function upload(name, file = join(fixtures,name)) {
    const data = readFileSync(file), size=data.length
    const {id:batch} = await call('importPlan',{files:[{path:name,size}]})
    const attempt = randomUUID()
    await call('importApprove',{batch,attempt,indexes:[0]})
    const {id} = await call('upload',{mode:'start',batch,index:0,name,size})
    for (let offset=0;offset<size;offset+=192*1024) await call('upload',{id,mode:'append',offset,data:data.subarray(offset,offset+192*1024).toString('base64')})
    await call('upload',{mode:'finish',id,revision:createHash('sha256').update(data).digest('hex')})
    await call('importStart',{batch,attempt})
    return batch
  }
  async function waitForTask(interval) {
    let task
    do {
      await wait(interval)
      task = await call('status')
    } while (task.state === '进行中')
    return task
  }
  async function finish(choice, expected='done') {
    let prompts=0
    for (;;) {
      const state = await call('importState')
      if (state.recognition) {
        prompts++
        assert.ok(choice && prompts===1)
        assert.ok(state.recognition.summary[0].includes(model))
        await call('recognitionDecision',{batch:state.id,token:state.recognition.token,choice})
      }
      if (!state.running) {
        const item = state.entries[0]
        assert.equal(item.state, expected, '导入状态异常，错误码 ' + (item.error?.code || '无'))
        assert.equal(prompts,choice ? 1 : 0)
        return item
      }
      await wait(120)
    }
  }
  try {
    session = (await call('librarySession')).instance
    const features=await call('components')
    assert.ok(features.pdf && features.image && features.render && features.mode==='smart')
    if (key) {
      const result=await call('kb_inspect',{probe:'embedding'})
      console.log('向量维度',result.dimension)
      assert.equal(result.dimension,4096)
    }
    if (process.env.WEKBGO_RECALL) {
      const folder = process.env.WEKBGO_RECALL
      const files = readdirSync(folder,{recursive:true})
      const cases = { '01':'Avonmouth','06':'Beek','09':'Hydrocracker Grangemouth','11':'Glamorgan','12':'Chemstar','17':'Flixborough','22':'PEMEX LPG','24':'Pasadena','27':'Liquid Nitrogen Storage Tank','33':'Milford Haven' }
      for(const id of Object.keys(cases)) {
        const file=files.find(f=>f.includes('HSE'+id+'_') && /[.]pdf$/i.test(f))
        assert.ok(file)
        await upload('report-'+id+'.pdf',join(folder,file))
        await finish()
      }
      for(const mode of ['keyword','hybrid']) {
        const ranks=[]
        for (const [id,query] of Object.entries(cases)) {
          const hits=(await call('kb_search',{query,mode,limit:5})).results
          if (key && mode==='hybrid') assert.ok(hits.some(hit=>hit.channels.includes('rerank')))
          ranks.push(hits.findIndex(h=>h.path.endsWith('report-'+id+'.pdf'))+1)
        }
        console.log(mode, '首个相关结果排名',ranks.join(','),'Recall@5',ranks.filter(Boolean).length/ranks.length)
        assert.ok(ranks.every(Boolean))
      }
      assert.equal(calls.length,0)
      return
    }
    if (process.env.WEKBGO_FIGURE_TEST) {
      await upload('figure.pdf')
      await finish('once')
      const initial = await call('status')
      const {path,revision,report} = initial
      assert.ok(initial.calls > 0)
      if (key) {assert.ok(initial.usage?.inputTokens > 0);assert.ok(initial.requests?.peak > 0)}
      assert.equal(report.figures,1)
      const {figures} = await call('figures',{path,revision})
      assert.equal(figures[0].status,'ready')
      assert.ok(Math.abs(figures[0].box[0]-.1)<.002)
      assert.ok((await call('figureImage',{path,revision,figure:figures[0].id})).image.length>500)
      console.log('DSH 实机图文导入、裁剪、描述、原页坐标与回读通过，模型调用',initial.calls)
      assert.match(figures[0].description,/30/)
      assert.match(figures[0].description,/升|增|上升/)
      assert.match(figures[0].description,/降|减|回落/)
      const query='压力'
      for (const mode of ['keyword','hybrid']) {
        const hits=(await call('kb_search',{query:'30 kPa',mode})).results
        const hit=hits.find(r=>r.kind==='caption' && r.attachment===figures[0].id && r.path===path)
        assert.ok(hit && /30/.test(hit.snippet),'未召回图内读数 '+mode)
        console.log('图内读数召回',mode,hits.indexOf(hit)+1)
      }
      for (const mode of ['keyword','hybrid']) {
        const hits = (await call('kb_search',{query,mode})).results
        assert.ok(hits.some(r=>r.kind==='caption' && r.attachment===figures[0].id && r.path===path),
          JSON.stringify({mode,hasPressure:/压力/.test(figures[0].description),hits:hits.map(({kind,attachment,page})=>({kind,attachment,page}))}))
        if (key && mode==='hybrid') assert.ok(hits.some(hit=>hit.channels.includes('rerank')))
        console.log('图文召回',mode,hits.length)
      }
      if (!key) {
        const sessionId = 'session-' + randomUUID()
        const {agent} = await ctx.get('agents').create({sessionId,meta:{cwd:process.cwd()},agentOptions:{provider:'test-vision',model}})
        await agent.whenIdle()
        const {libraries} = await call('selection',{sessionId})
        await call('selection',{sessionId,ids:[libraries[0].id]})
        const search = ctx.get('tools').getRegistration('kb_search',agent)
        const result = JSON.parse(await search.execute({query,mode:'keyword'},{agent,signal}))
        const block = result.results.find(hit=>hit.kind==='caption').imageMarkdown[0]
        const ref = block.split('\n')[1]
        assert.ok((await call('chatFigure',{sessionId,ref})).image.length > 500)
        await assert.rejects(call('chatFigure',{sessionId:randomUUID(),ref}),/已失效/)
        await call('selection',{sessionId,ids:[]})
        await assert.rejects(call('chatFigure',{sessionId,ref}),/不可用/)
        console.log('聊天图文引用、异会话拒绝和撤权通过')
      }
      if (key && process.env.WEKBGO_ONLINE_BUSINESS) {
        const { testOnlineConversation } = await import('./online-business.mjs')
        await testOnlineConversation(ctx,anchor,call,{path,revision,figure:figures[0],signal})
      }
      const count=calls.length
      await call('kb_import',{path,revision,supplement:true})
      assert.equal((await waitForTask(150)).state,'已完成')
      await call('kb_reindex',{mode:'rebuild'})
      assert.equal((await waitForTask(150)).state,'已完成')
      assert.equal(count,calls.length)
      assert.equal((await call('status')).calls || 0,0)
      assert.ok((await call('kb_search',{query,mode:'hybrid'})).results.some(r=>r.attachment===figures[0].id))
      console.log('补充与重建未重复调用视觉模型')
      const image = figures[0]
      const content = '测点蓝线峰值校验。'+image.description
      const corrected = await call('saveCorrection',{path,revision,page:image.page,figure:image.id,asset:image.asset,status:image.status,previous:image.description,content})
      assert.equal(corrected.state,'已完成')
      assert.equal(corrected.calls,0)
      assert.equal(calls.length,count)
      const revised = (await call('figures',{path,revision})).figures[0]
      assert.equal(revised.description,content)
      assert.equal(revised.manual,true)
      const manual = (await call('kb_search',{query:'测点蓝线峰值校验',mode:'hybrid'})).results.find(r=>r.attachment===image.id && r.path===path)
      assert.ok(manual?.manual && !manual.generated)
      if (key) assert.ok(manual.channels.includes('rerank'))
      console.log('人工图片描述回读、混合检索、来源和视觉零调用通过')
      await upload('figure-scan.pdf'); await finish('once')
      const scanned = await call('status')
      const found = await call('figures',{path:scanned.path,revision:scanned.revision})
      const chart = found.figures.find(f=>f.status==='ready')
      assert.ok(chart && scanned.report.indexed)
      if (key) {
        assert.match(chart.description,/压力|pressure/i)
        const expected=[.1,.1875,.9,.5875]
        assert.ok(chart.box.every((x,i)=>Math.abs(x-expected[i])<.1),JSON.stringify(chart.box))
      }
      assert.ok(chart.crop && chart.crop.every((x,i)=>i<2 ? x<=chart.box[i] : x>=chart.box[i]))
      assert.ok(scanned.calls>0)
      console.log('整页扫描图联合转录、定位和描述通过',JSON.stringify({box:chart.box,crop:chart.crop,calls:scanned.calls,requests:scanned.requests}))
      if (!key) {
        for (const file of ['scan.pdf','chart.png']) {
          await upload(file); await finish('once')
          const task=await call('status')
          assert.ok(task.report.figures>0 && task.report.indexed)
        }
      }
      return
    }
    const corpus = process.env.WEKBGO_PDF_CORPUS
    if (corpus) {
      const files = readdirSync(corpus, {recursive:true}).filter(f => /[.]pdf$/i.test(f))
      assert.ok(files.length)
      let indexed = 0, pending = 0, pages = 0, failed = 0
      for (const [i, file] of files.entries()) {
        await upload('sample-' + i + '.pdf', join(corpus, file))
        let state
        do {
          await wait(120)
          state = await call('importState')
          assert.ok(!state.recognition && !calls.length)
        } while (state.running)
        const row = state.entries[0], job = await call('status')
        if (!['done','review'].includes(row.state) || job.id !== row.jobId) {
          failed++
          console.log('样本异常', i, row.state, row.reason)
          continue
        }
        indexed += job.report.indexedPages
        pending += job.report.review?.length || 0
        pages += job.report.pages
        if (file.includes('ext038')) {
          assert.equal(job.report.pages, 112)
          assert.ok(job.report.indexedPages > 0)
          assert.ok((await call('render', {path:job.path, revision:job.revision, page:81})).image)
        }
      }
      console.log('离线资料统计', {files:files.length, pages, indexed, pending, failed})
      assert.equal(failed,0)
      const results = await call('kb_search',{query:'explosion',mode:'hybrid'})
      assert.ok(results.results.length)
      return
    }
    if (process.env.WEKBGO_PUBLIC_PDF) {
      const directory = process.env.WEKBGO_PUBLIC_PDF
      const names = readdirSync(directory)
      const sample = names.find(f => f.startsWith('HSE09_') && f.endsWith('.pdf'))
      assert.ok(sample)
      await upload('public.pdf',join(directory,sample))
      await finish()
      const previous = await call('status')
      assert.equal(previous.report.pages,2)
      await call('retryPDF',{id:previous.id,path:previous.path,transcript:true})
      const task = await waitForTask(250)
      assert.equal(task.state, '已完成')
      assert.deepEqual([...calls].sort((a,b)=>a-b),[1,2])
      assert.equal(task.report.indexedPages,2)
      assert.ok(Object.values(task.report.sources).includes('VLM 纯文字转录'))
      const hits = await call('kb_search',{query:'Grangemouth',mode:'hybrid'})
      assert.ok(hits.results.some(row => row.channels.includes('rerank') && row.path === previous.path))
      console.log('公开报告检索与重排通过')
      return
    }
    await upload('source.pdf'); await finish(); assert.equal(calls.length,0)
    await upload('scan.pdf'); await finish('skip','retained'); assert.equal(calls.length,0)
    await upload('mix.pdf'); await finish('remember',key ? 'done':'review')
    // 同一文件的页图并发识别，按批次核对页码和次数，保留实际请求顺序供诊断。
    assert.deepEqual([...calls].sort((a,b) => a-b), [2,4])
    let job = await call('status')
    assert.equal(job.report.indexedPages,key ? 4 : 3)
    if (!key) {
      await call('retryPDF',{path:job.path,id:job.id,page:4,transcript:true})
      job = await waitForTask(100)
      assert.equal(job.report.indexedPages,4)
      assert.equal(job.report.sources[4], 'VLM 纯文字转录')
      assert.deepEqual(calls.slice(2), [4])
    }
    assert.match((await call('kb_read',{path:job.path,page:2})).content,/压力容器安全检查/)
    const hits=await call('kb_search',{query:'压力容器安全检查',mode:'hybrid'})
    assert.ok(JSON.stringify(hits).includes('mix.pdf'))
    if (key) assert.ok(hits.results[0].channels.includes('rerank'))
    assert.ok((await call('components')).granted)
    if (!key) {
      await upload('features.pdf'); await finish()
      assert.deepEqual(calls.slice(3).sort((a,b) => a-b), [2,4])
      await upload('table.png'); await finish()
      assert.deepEqual(calls.slice(5), [1])
      const service = ctx.get('settings')
      const ns = 'wekbgo-harness'
      const revision = service.describe().find(row => row.ns === ns).revision
      const row = {root:join(process.cwd(),'smart-vault'), name:'合成资料',registration:randomUUID(),smartDefault:true}
      await service.mutate(ns,[{op:'set',path:['libraries'],value:[row]}],revision)
      const old = session
      session = (await call('librarySession')).instance
      assert.notEqual(session,old)
      assert.equal((await call('components')).granted,false)
      await upload('formula.png'); await finish('skip','retained')
      assert.equal(calls.length, 6)
    }
    console.log('DSH 智能解析通过，实际调用页面',calls)
  } finally { cleanup() }
}
