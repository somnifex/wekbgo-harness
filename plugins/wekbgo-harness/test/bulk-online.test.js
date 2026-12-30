import test from 'node:test'
import assert from 'node:assert/strict'
import { hasCitation } from './online-business.mjs'
import { retryFailures, selectBatch, selectBulkFiles } from './bulk-online.mjs'

test('快照恢复只重试失败文件，校验文件版本和索引',async()=>{
  const job={path:'资料/B.pdf',revision:'rev'}
  const files=[{state:'done',job:{path:'资料/A.pdf',revision:'a'},figures:[{status:'ready'}]},
    {state:'failed',job,error:{code:'TRANSPORT'}}]
  const signal=new AbortController().signal
  const calls=[]
  const run=async(op,args)=>{
    calls.push([op,args])
    return op==='figures' ? {figures:[]} : {...job,state:'已完成',cached:1,calls:1,report:{pages:2,indexedPages:2}}
  }
  const report={}
  await retryFailures(run,report,()=>{},signal,files)
  assert.deepEqual(calls,[['kb_import',job],['figures',job]])
  assert.equal(report.documents[0].cached,1)
  assert.equal(report.summary.failedFigures,0)
  for (const change of [{revision:'other'},{report:{indexedPages:0}}]) {
    await assert.rejects(retryFailures(async(...args)=>({...await run(...args),...change}),{},()=>{},signal,files),/未全部完成复验/)
  }
})

test('边界样本选择按不区分大小写的文件名匹配且保持源顺序',()=>{
  const names=['a/Dow Louisiana.pdf','b/Donaldson Enterprises.pdf','c/Morton International.pdf','d/Motiva.pdf','e/Unrelated.pdf']
  assert.deepEqual(selectBulkFiles(names,'dow louisiana,Donaldson,Morton,motiva'),names.slice(0,4))
})

test('边界样本未匹配或超出上限时立即失败',()=>{
  assert.throws(()=>selectBulkFiles(['a/Dow.pdf'],'dow,missing'),/有边界样本未匹配/)
  assert.throws(()=>selectBulkFiles(['a/Dow.pdf','b/Dow second.pdf'],'dow',1),/边界样本须匹配/)
})

test('默认只跑边界，半量稳定覆盖历史故障及召回目标，全量须显式指定',()=>{
  const targets=['Dow Louisiana','Donaldson Enterprises','Morton International','Motiva','NTSB_PAR1902_','csb033_',
    ...['01','06','09','11','12','17','22','24','27','33'].map(n=>'HSE'+n+'_')].map(s=>s+'.pdf')
  const names=[...targets,...Array.from({length:98},(_,i)=>i+'.pdf')].sort()
  assert.equal(selectBatch(names).length,4)
  const half=selectBatch(names,'half')
  assert.equal(half.length,57)
  assert.deepEqual(half,selectBatch(names,'half'))
  assert.ok(targets.every(path=>half.includes(path)))
  assert.deepEqual(selectBatch(names,'full'),names)
  assert.throws(()=>selectBatch(names,'half','Motiva'))
  assert.throws(()=>selectBatch(names,'unknown'))
})

test('问答引用必须与目标文件和证据页对应，支持跨段落及连续区间',()=>{
  const rows=[{path:'资料/A.pdf',page:10,sources:[{page:11}]},{path:'资料/B.pdf',page:12}]
  assert.ok(hasCitation('A.pdf\n'+ '正文'.repeat(200)+'第10–11页',rows,'A.pdf'))
  assert.ok(hasCitation('A.pdf pp. 10-11，B.pdf 第12页',rows,'A.pdf'))
  assert.ok(!hasCitation('A.pdf 第10–12页',rows,'A.pdf'))
  assert.ok(!hasCitation('A.pdf 第1页，B.pdf 第10页',rows,'A.pdf'))
  assert.ok(!hasCitation('A.pdf 第12页',rows,'A.pdf'))
  assert.ok(!hasCitation('A.pdf 第1页，未查到.pdf 第10页',rows,'A.pdf'))
  rows.push({path:'另一目录/A.pdf',page:10})
  assert.ok(!hasCitation('A.pdf 第10页',rows,'资料/A.pdf'))
  assert.ok(hasCitation('资料/A.pdf 第10页',rows,'资料/A.pdf'))
})
