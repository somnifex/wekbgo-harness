import test from 'node:test'
import assert from 'node:assert/strict'
import { defaults, routeNames } from '../lib/config.js'
import { effectiveConfig, executionChanged, resolveVisionRoute } from '../lib/recognition.js'
import { grantChanged, updateOverrides, recognitionFields } from '../lib/recognitionSettings.js'
import { createParsePlan } from '../lib/parsePlan.js'
import { grantKey, pageConsent } from '../lib/parseConsent.js'
import { createImportQueue } from '../lib/importQueue.js'

const signal = new AbortController().signal
const row = { root:'vault', registration:'one', smartDefault:true }
const config = effectiveConfig(defaults, row)
const route = { provider:'test', model:'image' }
const host = { attachments:{}, llm:{
  listProviders:()=>[{id:'bad'}, {id:'test'}],
  listModels(provider) {
    if (provider==='bad') throw Error('unavailable')
    return [{id:'text',inputModalities:['text']},{id:'image',inputModalities:['text','image']}]
  },
  resolveModelInfo: (provider,model)=>({inputModalities:[model]}),
} }
const info = { revision:'a'.repeat(64), pages:1400, selected:2, pageNumbers:[2,1200] }
const args = { path:'note.pdf',revision:info.revision }
const plan = (cfg=config, source=info, target=host, request=args, run=assert.fail) => createParsePlan(target,cfg,request,source,run,signal)

test('新库默认智能，旧库保留原模式，显式本地优先于新库默认值', () => {
  assert.equal(config.parser,'smart')
  assert.equal(effectiveConfig(defaults,{root:'old'}).parser,'auto')
  assert.equal(effectiveConfig({...defaults,parser:'local'},row).parser,'local')
  assert.equal(effectiveConfig(defaults,{...row,recognition:{parser:'vlm',recognitionScope:'all'}}).allowWholeDocument,false)
  assert.equal(executionChanged(config,{...config,listPageSize:30}),false)
  assert.equal(executionChanged(config,{...config,registration:'two'}),true)
})
test('纯文字与无需识别的文档不调用模型目录', async () => {
  const none = { get llm(){ assert.fail() } }
  assert.equal((await plan(config,{...info,pageNumbers:[],selected:0},none)).nativeOnly,true)
  assert.equal(await plan(config,{},none,{path:'book.md'}),undefined)
})
test('长文档仅提交预检选出的页，变更版本、越界、重复或混入其他页均阻止',async()=>{
  assert.deepEqual((await plan()).pages,[2,1200])
  for (const pageNumbers of [[2,2],[2,1401],[0,2],[1]]) await assert.rejects(plan(config,{...info,pageNumbers}),/范围/)
  await assert.rejects(plan(config,{...info,revision:'changed'}),/版本/)
  await assert.rejects(plan(config,info,host,{...args,page:2}),/范围/)
  assert.deepEqual((await plan(config,{...info,selected:1,pageNumbers:[2]},host,{...args,page:2})).pages,[2])
})
test('当前对话仅文字时自动选用可用模型，跟随模式不换模型',async()=>{
  const agent={model:{current:()=>({...route,model:'text'})}}
  assert.deepEqual(await resolveVisionRoute(host,config,agent,signal),route)
  assert.equal(await resolveVisionRoute(host,{...config,visionSelection:'current'},agent,signal),undefined)
  await assert.rejects(plan({...config,visionSelection:'fixed',visionProvider:'test',visionModel:'text'}),/指定模型/)
})
test('离线优先、不可用时回退和关闭离线识别',async()=>{
  assert.equal((await plan({...config,offlineOcr:'prefer'},info,{},args,()=>({ocr:true}))).nativeOnly,false)
  assert.equal((await plan({...config,offlineOcr:'prefer'},info,host,args,()=>({ocr:false}))).model,'image')
  assert.equal((await plan(config,info,{})).nativeOnly,false)
  assert.equal((await plan({...config,offlineOcr:'off'},info,{})).nativeOnly,true)
})
test('记住页图授权按登记、目录、范围和模型隔离，不能授予原件权限',async()=>{
  let current={...row}
  const consent=pageConsent(config,()=>[current],(_,__,key)=>{current.pageGrant=key})
  await consent.rememberPages(route)
  assert.ok(consent.hasPageGrant(route))
  for(const patch of [{root:'new'},{registration:'two'},{recognitionScope:'all'},{parser:'vlm'}]) assert.notEqual(grantKey({...config,...patch},route),current.pageGrant)
  assert.equal(consent.hasPageGrant({...route,model:'other'}),false)
  assert.deepEqual(routeNames(config,'kb_import',args),[])
  assert.equal(config.allowWholeDocument,false)
  delete current.pageGrant
  assert.equal(consent.hasPageGrant(route),false)
})
test('多文件逐个确认，跳过和等待时取消均不调用模型，重启后复用已保存原件',async()=>{
  const records=new Map()
  const worker=async()=>({request(method,{mode,key,record}){
    if(method==='kb_preflight') return info
    assert.equal(method,'kb_record')
    if(mode==='put') records.set(key,structuredClone(record))
    else return records.get(key)
  }})
  const make=()=>createImportQueue(config,worker,{snapshot:()=>null,start:assert.fail},worker,host)
  const q=make()
  const batch={id:'sample',entries:['one.pdf','two.pdf'].map((path,index)=>({index,path,state:'waiting',saved:{...args,path}}))}
  await q.start(batch,new Set([0,1]))
  await new Promise(resolve=>setImmediate(resolve))
  const first=q.snapshot(batch).recognition
  assert.equal(first.path,'one.pdf')
  batch.decide('skip')
  await new Promise(resolve=>setImmediate(resolve))
  assert.notEqual(q.snapshot(batch).recognition.token,first.token)
  await q.cancel(batch)
  const saved=await make().restore()
  assert.deepEqual(saved.entries.map(r=>r.state),['retained','cancelled'])
  assert.equal(saved.entries[0].saved.revision,info.revision)
  assert.equal(saved.prompt,undefined)
})

test('旧快照保持独立，单独恢复视觉模型不影响精细预设和布尔开关', () => {
  const global = { ...config, visionSelection:'fixed', visionProvider:'test', visionModel:'new' }
  const old = { ...global, visionModel:'old', recognitionQuality:'precise', parseBudget:128, keepImages:false }
  const snapshot = Object.fromEntries(recognitionFields.map(k => [k,old[k]]))
  const before = effectiveConfig(global, { ...row, recognition:snapshot })
  const recognition = updateOverrides(snapshot, {}, ['vision'])
  const after = effectiveConfig(global, { ...row, recognition })
  assert.equal(before.visionModel,'old')
  assert.equal(after.visionModel,'new')
  assert.equal(after.keepImages,false)
  assert.equal(after.parseBudget,undefined)
  assert.ok(grantChanged(before,after))
  assert.ok(executionChanged(after,effectiveConfig(old, { ...row, recognition })))
  assert.equal(grantChanged(after,{ ...after, parseBudget:32 }),false)
})

test('本库跟随对话时清空全局固定模型，新的接收方不沿用原件权限', async () => {
  const global = { ...config, parser:'vlm', visionSelection:'fixed', visionProvider:'test', visionModel:'image', allowWholeDocument:true }
  const change = { visionSelection:'current', visionProvider:'', visionModel:'' }
  const recognition = updateOverrides({}, change, [], { ...global, ...change })
  assert.deepEqual(recognition,{...change,visionConnection:'host',visionUrl:'',visionCredential:''})
  const local = effectiveConfig(global, { ...row, recognition })
  assert.equal(local.allowWholeDocument,false)
  assert.equal(await resolveVisionRoute(host,local,null,signal),undefined)
  assert.equal(grantChanged(global,local),true)
})
