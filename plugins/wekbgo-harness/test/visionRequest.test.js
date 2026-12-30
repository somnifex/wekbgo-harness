import assert from 'node:assert/strict'
import test from 'node:test'
import { createServer } from 'node:http'
import { once } from 'node:events'
import { setTimeout as delay } from 'node:timers/promises'
import { requestDefaults, thinkingParameters, selectEffort, validateRequestSettings, createVisionRuntime, executeVision, stripThinking } from '../lib/visionRequest.js'

test('思考配置支持常见协议且低档不会开启无上限思考', () => {
  for (const format of ['enable_thinking','chat_template_kwargs','thinking','reasoning_effort']) {
    assert.ok(Object.keys(thinkingParameters({...requestDefaults,visionThinkingFormat:format})).length)
  }
  assert.deepEqual(thinkingParameters({...requestDefaults,visionThinking:'low',visionThinkingFormat:'reasoning_effort'}),{reasoning_effort:'low'})
  assert.throws(()=>thinkingParameters({...requestDefaults,visionThinking:'low'}),/仅支持关闭/)
  assert.throws(()=>thinkingParameters({...requestDefaults,visionThinkingFormat:'custom',visionThinkingParams:JSON.stringify({thinking:{secret:'x'}})}),/嵌套字段/)
  assert.throws(()=>thinkingParameters({...requestDefaults,visionThinkingFormat:'custom',visionThinkingParams:JSON.stringify({messages:[]})}),/控制字段/)
  for (const params of [{thinking:{constructor:0}}, {thinking:{type:'enabled'}}, {enable_thinking:true}, {}]) {
    assert.throws(()=>thinkingParameters({...requestDefaults,visionThinkingFormat:'custom',visionThinkingParams:JSON.stringify(params)}))
  }
  assert.equal(selectEffort({reasoning:{efforts:[{id:'high'},{id:'low'},{id:'none'}]}}),'none')
  assert.equal(selectEffort({reasoning:{efforts:[{id:'low'}]}},'follow'),undefined)
  assert.throws(()=>validateRequestSettings({...requestDefaults,visionConcurrency:0}),/最大并发/)
  assert.equal(stripThinking('<think>checking</think> {}'),'{}')
})

test('调度限制并发，失败重试释放位置，排队取消立即清除', async () => {
  const runtime=createVisionRuntime({...requestDefaults,visionConcurrency:2,visionRetries:1})
  let active=0,peak=0
  await Promise.all(Array.from({length:8},()=>runtime.run(new AbortController().signal,async()=>{active++;peak=Math.max(peak,active);await delay(5);active--})))
  assert.equal(peak,2);assert.equal(runtime.snapshot().active,0)
  let attempts=0
  await runtime.run(new AbortController().signal,async()=>{if(!attempts++) throw Object.assign(new Error('retry'),{code:'EMPTY_RESPONSE'})})
  assert.equal(attempts,2);assert.equal(runtime.snapshot().retries,1)
  const single=createVisionRuntime({...requestDefaults,visionConcurrency:1})
  const running=single.run(new AbortController().signal,()=>delay(25))
  const controller=new AbortController()
  const queued=single.run(controller.signal,()=>assert.fail('cancelled work started'))
  controller.abort();await assert.rejects(queued,{name:'AbortError'});await running
  assert.equal(single.snapshot().waiting,0)
})

test('兼容视觉请求接受 PNG 和 JPEG，拒绝 PDF，鉴权失败不重试', async () => {
  let status=200,calls=0,seen=[],finish='stop'
  const server=createServer(async(req,res)=>{
    calls++;let body='';for await(const b of req)body+=b
    seen.push(JSON.parse(body));res.writeHead(status,{'Content-Type':'application/json'})
    res.end(JSON.stringify({choices:[{finish_reason:finish,message:{content:'<think>hidden</think>{}'}}],usage:{completion_tokens:8}}))
  }).listen(0,'127.0.0.1');await once(server,'listening')
  try {
    let bytes=Buffer.from('89504e470d0a1a0a0000000000000000','hex')
    const config={...requestDefaults,visionConnection:'compatible',visionModel:'vision',visionUrl:'http://127.0.0.1:'+server.address().port+'/v1/'}
    const host={visionRuntime:createVisionRuntime(config),attachments:{readImage:async()=>({data:bytes})}}
    const request={signal:new AbortController().signal,messages:[{role:'user',content:[{type:'image',attachment:{}}]}]}
    assert.equal((await executeVision(host,request)).raw,'{}')
    assert.ok(seen[0].messages[0].content[0].image_url.url.startsWith('data:image/png'))
    bytes=Buffer.from('ffd8ff00000000000000000000000000','hex');await executeVision(host,request)
    assert.ok(seen[1].messages[0].content[0].image_url.url.startsWith('data:image/jpeg'))
    assert.equal(seen[1].enable_thinking,false);assert.equal(seen[1].max_tokens,8192)
    bytes=Buffer.from('%PDF-1.7');await assert.rejects(executeVision(host,request),/图像无效/);assert.equal(calls,2)
    bytes=Buffer.from('ffd8ff','hex');status=401;await assert.rejects(executeVision(host,request),/HTTP 401/);assert.equal(calls,3)
    status=200
    for(const [reason,code] of [['length','OUTPUT_LIMIT'],['content_filter','CONTENT_FILTER'],['tool_calls','RESPONSE_FORMAT']]) {
      finish=reason
      await assert.rejects(executeVision(host,request),{code})
    }
    assert.equal(calls,6)
  } finally {server.closeAllConnections();server.close()}
})

test('超时释放活动位置，宿主重试重新准备请求', async () => {
  const timed = createVisionRuntime({...requestDefaults,visionTimeout:0.01,visionRetries:0})
  await assert.rejects(timed.run(new AbortController().signal,signal=>delay(1000,undefined,{signal})),{code:'TIMEOUT'})
  assert.equal(timed.snapshot().active,0)
  let prepared=0, consumed=0
  const states=[]
  const host={visionRuntime:createVisionRuntime({...requestDefaults,visionRetries:1}),llm:{prepareCall:async()=>{prepared++;return {config:{maxTokens:256,reasoningEffort:'none'},stream:()=>[]}}}}
  const result=await executeVision(host,{signal:new AbortController().signal},state=>states.push(state),async()=>{
    if(!consumed++)throw Object.assign(new Error('empty'),{code:'EMPTY_RESPONSE'})
    return {raw:'ok'}
  })
  assert.equal(result.raw,'ok');assert.equal(prepared,2)
  assert.equal(host.visionRuntime.snapshot().active,0)
  assert.ok(states.some(state=>state.thinking==='none'))
})

test('大量任务的在途缓冲受并发约束', async () => {
  const runtime=createVisionRuntime({...requestDefaults,visionConcurrency:2})
  let bytes=0,peak=0
  await Promise.all(Array.from({length:128},()=>runtime.run(new AbortController().signal,async()=>{
    const buffer=Buffer.alloc(1024*1024,42);bytes+=buffer.length;peak=Math.max(peak,bytes)
    await delay(1);assert.equal(buffer[0],42);bytes-=buffer.length
  })))
  assert.equal(peak,2*1024*1024);assert.equal(bytes,0)
  assert.deepEqual(runtime.snapshot(),{active:0,peak:2,waiting:0,retries:0,limit:2})
})
