// 在隔离的 DSH 中通过已安装插件的管理接口导入合成资料。
import assert from 'node:assert/strict'
import { createHash, randomUUID } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { setTimeout as wait } from 'node:timers/promises'

export async function installVisionAdapter(ctx, anchor) {
  const { LlmAdapter } = await import(anchor + '/dsh-llm/lib/index.js')
  const provider = 'test-vision', model = 'Qwen4-35B-A3B'
  const calls = []
  const key = process.env.WEKBGO_TEST_AI_KEY
  const signal = AbortSignal.timeout(310000)
  if (key) {
    const credentials = ctx.get('credentials')
    const original = credentials.resolve.bind(credentials)
    credentials.resolve = async ref => ['WEKBGO_TEST_EMBED','WEKBGO_TEST_RANK'].includes(ref) ? { value:key } : original(ref)
  }
  class Adapter extends LlmAdapter {
    async resolveModel() { return { provider, id:model, name:model, inputModalities:['text','image'] } }
    async listModels() { return [await this.resolveModel()] }
    async *stream(options) {
      assert.equal(options.model,model)
      const blocks = options.messages[0].content
      const prompt = blocks.find(b => b.type === 'text').text
      const page = Number(prompt.match(/当前页码 (\d+)/)[1])
      calls.push(page)
      const { data } = await ctx.get('attachments').readImage(blocks.find(b => b.type === 'image').attachment,signal)
      assert.ok(data.length > 100)
      let text = JSON.stringify({ page, text:'压力容器安全检查',review:page === 4 && calls.length === 2,binding:prompt.split('binding=')[1] })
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
        if (!text?.includes('压力容器安全检查')) console.error('样张转录不符', page,result.choices[0].finish_reason)
        assert.ok(text?.includes('压力容器安全检查'), '转录不符')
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
  async function upload(name) {
    const data = readFileSync(join(fixtures,name)), size=data.length
    const {id:batch} = await call('importPlan',{files:[{path:name,size}]})
    const attempt = randomUUID()
    await call('importApprove',{batch,attempt,indexes:[0]})
    const {id} = await call('upload',{mode:'start',batch,index:0,name,size})
    for (let offset=0;offset<size;offset+=192*1024) await call('upload',{id,mode:'append',offset,data:data.subarray(offset,offset+192*1024).toString('base64')})
    await call('upload',{mode:'finish',id,revision:createHash('sha256').update(data).digest('hex')})
    await call('importStart',{batch,attempt})
    return batch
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
        if (item.state!==expected) console.log('意外状态',item,await call('status'))
        assert.equal(item.state,expected)
        assert.equal(prompts,choice ? 1 : 0)
        return item
      }
      await wait(120)
    }
  }
  try {
    session = (await call('librarySession')).instance
    const features=await call('components')
    console.log('已安装主包能力',features)
    assert.ok(features.pdf && features.image && features.render && !features.ocr && features.mode==='smart')
    if (key) {
      const result=await call('kb_inspect',{probe:'embedding'})
      console.log('向量维度',result.dimension)
      assert.equal(result.dimension,4096)
    }
    await upload('source.pdf'); await finish(); assert.equal(calls.length,0)
    await upload('scan.pdf'); await finish('skip','retained'); assert.equal(calls.length,0)
    await upload('mix.pdf'); await finish('remember',key ? 'done':'review')
    assert.deepEqual(calls,[2,4])
    let job = await call('status')
    assert.equal(job.report.indexedPages,key ? 4 : 3)
    if (!key) {
      await call('retryPDF',{path:job.path,id:job.id,page:4})
      do { await wait(100); job = await call('status') } while (job.state==='进行中')
      assert.equal(job.report.indexedPages,4)
      assert.deepEqual(calls,[2,4,4])
    }
    assert.match((await call('kb_read',{path:job.path,page:2})).content,/压力容器安全检查/)
    const hits=await call('kb_search',{query:'压力容器安全检查',mode:'hybrid'})
    assert.ok(JSON.stringify(hits).includes('mix.pdf'))
    if (key) assert.ok(hits.results[0].channels.includes('rerank'))
    console.log('检索结果',JSON.stringify(hits).slice(0,430))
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
