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
    credentials.resolve = async ref => ['WEKBGO_TEST_EMBED','WEKBGO_TEST_RANK'].includes(ref) ? { value:key } : original(ref)
  }
  class Adapter extends LlmAdapter {
    async resolveModel(provider, id) { return { provider, id, name:id, inputModalities:['text','image'] } }
    async listModels() { return Promise.all((emptyOnCall ? [model, 'Sample-Vision'] : [model]).map(id => this.resolveModel(provider, id))) }
    async *stream(options) {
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
      const page = Number(prompt.match(/当前页码 (\d+)/)[1])
      calls.push(page)
      const { data } = await ctx.get('attachments').readImage(blocks.find(b => b.type === 'image').attachment,signal)
      assert.ok(data.length > 100)
      let text = JSON.stringify({ page, text:calls.length === emptyOnCall ? '' : '压力容器安全检查',review:page === 4 && calls.length === 2,binding:prompt.split('binding=')[1] })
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
    assert.ok(features.pdf && features.image && features.render && !features.ocr && features.mode==='smart')
    if (key) {
      const result=await call('kb_inspect',{probe:'embedding'})
      console.log('向量维度',result.dimension)
      assert.equal(result.dimension,4096)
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
      assert.deepEqual(calls,[1,2])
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
    assert.deepEqual(calls,[2,4])
    let job = await call('status')
    assert.equal(job.report.indexedPages,key ? 4 : 3)
    if (!key) {
      await call('retryPDF',{path:job.path,id:job.id,page:4,transcript:true})
      job = await waitForTask(100)
      assert.equal(job.report.indexedPages,4)
      assert.equal(job.report.sources[4], 'VLM 纯文字转录')
      assert.deepEqual(calls,[2,4,4])
    }
    assert.match((await call('kb_read',{path:job.path,page:2})).content,/压力容器安全检查/)
    const hits=await call('kb_search',{query:'压力容器安全检查',mode:'hybrid'})
    assert.ok(JSON.stringify(hits).includes('mix.pdf'))
    if (key) assert.ok(hits.results[0].channels.includes('rerank'))
    assert.ok((await call('components')).granted)
    if (!key) {
      await upload('features.pdf'); await finish()
      assert.deepEqual(calls,[2,4,4,2,4])
      await upload('table.png'); await finish()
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
      assert.deepEqual(calls,[2,4,4,2,4,1])
    }
    console.log('DSH 智能解析通过，实际调用页面',calls)
  } finally { cleanup() }
}
