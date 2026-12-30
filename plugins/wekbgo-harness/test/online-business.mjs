import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'

// 单一来源允许在后续段落引用页码。多份报告只接受同一行、下一个文件名之前的页码。
export function hasCitation(answer, evidence, source = '') {
  const paths = [...new Set(evidence.map(row => row.path))]
  const links = [...answer.matchAll(/[.]pdf\b/gi)].map(match => {
    const end = match.index + match[0].length
    const prefix = answer.slice(0,end)
    const matches = paths.filter(path => prefix.endsWith(path.split('/').at(-1)))
    const path = matches.find(path => prefix.endsWith(path)) || (matches.length === 1 && matches[0])
    return {path,end}
  })
  const single = links.length && links.every(link => link.path === links[0].path)
  return links.some(({path,end},i) => {
    if (!path || !path.includes(source)) return false
    const section = single ? answer : answer.slice(end,links[i+1]?.end).split('\n')[0]
    const pages = new Set(evidence.filter(row => row.path === path).flatMap(row =>
      [row.page,...(row.sources || []).filter(span => !span.path || span.path === path).map(span => span.page)]))
    for (const match of section.matchAll(/(?:\b(?:pages?|pp?)\.?\s*)(\d+(?:\s*[-–—至、,，]\s*\d+)*)|(?:第\s*)?(\d+(?:\s*[-–—至、,，]\s*\d+)*)\s*页/gi)) {
      for (const range of (match[1] || match[2]).split(/[、,，]/)) {
        const [first,last=first] = range.split(/[-–—至]/).map(Number)
        if (first > 0 && last >= first && last-first < pages.size &&
            Array.from({length:last-first+1},(_,n)=>first+n).every(n=>pages.has(n))) return true
      }
    }
    return false
  })
}

// 适配器仅转换协议，工具选择、参数和最终回答均来自在线模型。
export async function testOnlineConversation(ctx, anchor, call, sample) {
  const { LlmAdapter, createUserMessage } = await import(anchor + '/dsh-llm/lib/index.js')
  const provider = 'online-business', model = 'Qwen4-35B-A3B'
  const trace = {requests:0,tools:[],answers:[],evidence:[]}
  const observed = new Set()
  function captureEvidence(value) {
    if (!value || typeof value !== 'object') return
    if (typeof value.path === 'string' && Number.isSafeInteger(value.page)) {
      const key=JSON.stringify([value.path,value.page,value.start,value.end])
      if (!observed.has(key)) {
        observed.add(key)
        trace.evidence.push({path:value.path,page:value.page,revision:value.revision,
          snippet:value.snippet || value.content, sources:value.sources})
      }
    }
    for (const nested of Object.values(value)) if (nested && typeof nested === 'object') captureEvidence(nested)
  }
  class Adapter extends LlmAdapter {
    async resolveModel() { return {provider,id:model,name:model,inputModalities:['text']} }
    async listModels() { return [await this.resolveModel()] }
    async *stream(options) {
      sample.signal.throwIfAborted()
      const messages = options.messages.map(message => {
        const text = message.content.filter(block=>block.type === 'text').map(block=>block.text).join('\n')
        if (message.role === 'tool') {
          try { captureEvidence(JSON.parse(text)) } catch {}
          return {role:'tool',tool_call_id:message.toolCallId,content:text || JSON.stringify(message.content)}
        }
        const calls = message.content.filter(block=>block.type === 'tool-call').map(block=>({id:block.id,type:'function',function:{name:block.name,arguments:typeof block.arguments === 'string' ? block.arguments : JSON.stringify(block.arguments)}}))
        return {role:message.role,content:text || null,...(calls.length && {tool_calls:calls})}
      })
      const definitions=(options.tools || []).filter(tool=>['kb_search','kb_read'].includes(tool.name)).map(tool=>({type:'function',function:{name:tool.name,description:tool.description,parameters:tool.parameters || tool.inputSchema || tool.schema}}))
      if(options.tools?.length) assert.ok(definitions.some(tool=>tool.function.name === 'kb_search'),'宿主未提供检索工具')
      const response=await fetch(process.env.WEKBGO_TEST_AI_URL+'/chat/completions',{
        method:'POST',signal:AbortSignal.any([sample.signal,options.signal,AbortSignal.timeout(90000)].filter(Boolean)),redirect:'error',headers:{'Content-Type':'application/json',Authorization:'Bearer '+process.env.WEKBGO_TEST_AI_KEY},
        body:JSON.stringify({model,messages,...(definitions.length && {tools:definitions,tool_choice:'auto'}),enable_thinking:false,max_tokens:2048,temperature:0,stream:false}),
      })
      assert.equal(response.status,200,'在线对话 HTTP '+response.status)
      const result=await response.json(), choice=result.choices?.[0]
      assert.ok(choice && ['stop','tool_calls'].includes(choice.finish_reason))
      if (definitions.length) trace.requests++
      let index=0
      if(choice.message.content) {
        if (definitions.length) trace.answers.push(choice.message.content)
        yield {type:'block-start',index,blockType:'text'}
        yield {type:'text-delta',index,text:choice.message.content}
        yield {type:'block-end',index:index++,block:{type:'text',text:choice.message.content}}
      }
      for(const tool of choice.message.tool_calls || []) {
        trace.tools.push({name:tool.function.name,arguments:tool.function.arguments})
        const block={type:'tool-call',id:tool.id,name:tool.function.name,arguments:tool.function.arguments}
        yield {type:'block-start',index,blockType:'tool-call'}
        yield {type:'tool-call-delta',index,id:block.id,name:block.name,argumentsDelta:block.arguments}
        yield {type:'block-end',index:index++,block}
      }
      if(result.usage) yield {type:'usage',usage:{inputTokens:result.usage.prompt_tokens,outputTokens:result.usage.completion_tokens}}
      yield {type:'finish',reason:{kind:choice.finish_reason === 'tool_calls' ? 'tool-calls' : 'stop'}}
    }
  }
  const unregister=ctx.get('llm').registerAdapter([provider],new Adapter())
  const approvals=ctx.get('approval'), originalApproval=approvals.request
  approvals.request=async request=>['kb_search','kb_read'].includes(request.toolName) ? 'allowed-once' : 'rejected'
  let currentAgent
  try {
    const sessionId='session-'+randomUUID()
    const {agent}=await ctx.get('agents').create({signal:sample.signal,sessionId,meta:{cwd:process.cwd()},agentOptions:{provider,model}})
    currentAgent=agent
    await agent.whenIdle()
    const {libraries}=await call('selection',{sessionId})
    await call('selection',{sessionId,ids:[libraries[0].id]})
    agent.followup(createUserMessage({content:[{type:'text',text:sample.question || '请检索当前知识库的压力曲线，说明变化趋势、峰值及其对应时间、横纵轴含义，指出来源文件和页码，并使用检索结果提供的 wekbgo-image 原始引用展示图片。请依据查到的资料回答。'}],source:{kind:'user'}}))
    let timer
    try { await Promise.race([agent.whenIdle(), new Promise((_,reject)=>{ timer=setTimeout(()=>reject(new Error('对话超时')),300000) })]) }
    finally { clearTimeout(timer) }
    assert.ok(trace.tools.some(tool=>tool.name === 'kb_search'),'在线模型未执行检索')
    const answer=trace.answers.at(-1) || ''
    if (sample.question) {
      assert.ok(answer.length > 100,'业务回答过短')
      for (const expected of sample.expected || []) assert.match(answer,expected)
      assert.ok(hasCitation(answer,trace.evidence,sample.source),'目标文件的引用页码不在返回证据中')
      console.log('真实在线批量库问答通过',JSON.stringify({requests:trace.requests,tools:trace.tools.map(tool=>tool.name),answerCharacters:answer.length}))
      return {requests:trace.requests,tools:trace.tools.map(tool=>tool.name),answerCharacters:answer.length,answer,evidence:trace.evidence}
    }
    assert.match(answer,/压力/);assert.match(answer,/时间|秒|Time/i);assert.match(answer,/升|增|上/);assert.match(answer,/降|减|回落/);assert.match(answer,/页|page/i);assert.match(answer,/figure[.]pdf/);assert.match(answer,/wekbgo-image/)
    assert.match(answer,/30\s*(?:kPa|千帕)/i)
    assert.match(answer,/1\s*(?:s|秒)/i)
    assert.ok(trace.evidence.some(r=>r.path.endsWith('figure.pdf') && /30/.test(r.snippet)),'检索证据未提供图内读数')
    const ref=answer.match(/wekbgo-image\s+([a-zA-Z0-9_-]+)/)?.[1]
    assert.ok(ref,'最终回答缺少有效图片引用')
    assert.ok((await call('chatFigure',{sessionId,ref})).image.length > 500)
    console.log('真实在线对话通过',JSON.stringify({requests:trace.requests,tools:trace.tools.map(tool=>tool.name),answerCharacters:answer.length,imageResolved:true}))
  } catch(error) { error.trace=trace; throw error }
  finally { currentAgent?.cancel({kind:'user'}); approvals.request=originalApproval; unregister() }
}
