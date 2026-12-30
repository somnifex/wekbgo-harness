import assert from 'node:assert/strict'
import { createHash, randomUUID } from 'node:crypto'
import { readFileSync, openSync, closeSync, readSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { join, sep } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { installVisionAdapter } from './recognition-smoke.mjs'
import { testOnlineConversation } from './online-business.mjs'

export function selectBulkFiles(allNames, patternText, maximum = 8) {
  const patterns = patternText.split(',').map(value=>value.trim().toLocaleLowerCase()).filter(Boolean)
  const names = allNames.filter(name=>patterns.some(pattern=>name.toLocaleLowerCase().includes(pattern)))
  assert.ok(names.length >= 1 && names.length <= maximum, '边界样本须匹配 1 至 ' + maximum + ' 份文件，实际匹配 ' + names.length + ' 份')
  assert.ok(patterns.every(pattern=>names.some(name=>name.toLocaleLowerCase().includes(pattern))), '有边界样本未匹配，请检查 WEKBGO_BULK_SAMPLE_PATTERNS')
  return names
}

const cases={'HSE01_':'Avonmouth','HSE06_':'Beek','HSE09_':'Hydrocracker Grangemouth','HSE11_':'Glamorgan','HSE12_':'Chemstar','HSE17_':'Flixborough','HSE22_':'PEMEX LPG','HSE24_':'Pasadena','HSE27_':'Liquid Nitrogen Storage Tank','HSE33_':'Milford Haven'}
const boundary = 'Dow Louisiana,Donaldson Enterprises,Morton International,Motiva'

// 保留既往失败与验收目标，在按目录排好的剩余文件中等距取样。
export function selectBatch(names, mode = 'samples', patterns) {
  if (mode === 'samples') return selectBulkFiles(names, patterns || boundary)
  assert.ok(['half','full'].includes(mode) && !patterns, '压力模式与自选样本冲突')
  assert.ok(names.length >= 100, '批量语料不足 100 份')
  const required = [...Object.keys(cases), ...boundary.split(','), 'NTSB_PAR1902_', 'csb033_']
  const chosen = new Set(selectBulkFiles(names, required.join(','), required.length))
  if (mode === 'full') return names
  const rest = names.filter(name => !chosen.has(name))
  const count = Math.ceil(names.length / 2) - chosen.size
  for (let i = 0; i < count; i++) chosen.add(rest[Math.floor((i + 0.5) * rest.length / count)])
  return names.filter(name => chosen.has(name))
}

export async function testBulkOnline(ctx, anchor) {
  const { cleanup } = await installVisionAdapter(ctx, anchor)
  const signal = AbortSignal.timeout(12 * 60 * 60 * 1000)
  const handler = ctx.get('connection').createSharedFetchHandler('/api')
  const report = { started: new Date().toISOString(), files: [], retrieval: [], conversations: [], memory: [], state: 'running' }
  const reportPath = process.env.WEKBGO_BULK_REPORT
  let session, sampleAt = 0
  const persist = () => {
    report.summary={files:report.files.length,failed:report.files.filter(f=>!['done','review'].includes(f.state)).length,pages:report.files.reduce((n,f)=>n+(f.job?.report?.pages||0),0),indexedPages:report.files.reduce((n,f)=>n+(f.job?.report?.indexedPages||0),0),reviewPages:report.files.reduce((n,f)=>n+(f.job?.report?.review?.length||0),0),calls:report.files.reduce((n,f)=>n+(f.job?.calls||0),0),figures:report.files.reduce((n,f)=>n+(f.job?.report?.figures||0),0),figureIssues:report.files.reduce((n,f)=>n+(f.job?.report?.figureIssues||0),0),seconds:Math.round((Date.now()-Date.parse(report.started))/1000)}
    writeFileSync(reportPath, JSON.stringify(report, null, 2))
  }
  async function call(op, args = {}, consent) {
    signal.throwIfAborted()
    const response = await handler.fetch(new Request('http://localhost/api/wekbgo-harness', {
      method:'POST', headers:{'Content-Type':'application/json'}, signal:AbortSignal.any([signal,AbortSignal.timeout(300000)]),
      body:JSON.stringify({op,args,session,consent}),
    }), {principal:{kind:'owner'}})
    const value = await response.json()
    if (!response.ok || value.error) throw new Error(op + ' ' + (value.error || response.status))
    if (value.targets) return call(op,args,value.token)
    return value.data ?? value
  }
  async function sampleMemory() {
    if (Date.now() - sampleAt < 15000) return
    sampleAt = Date.now()
    const memory = process.memoryUsage()
    report.memory.push({seconds:Math.round((Date.now()-Date.parse(report.started))/1000),rss:memory.rss,heapUsed:memory.heapUsed,external:memory.external})
  }
  try {
    session = (await call('librarySession')).instance
    const folder = process.env.WEKBGO_PDF_CORPUS
    const allNames = readdirSync(folder,{recursive:true}).filter(name=>/[.]pdf$/i.test(name)).sort()
    report.mode = process.env.WEKBGO_BULK_MODE || 'samples'
    const names = selectBatch(allNames, report.mode, process.env.WEKBGO_BULK_SAMPLE_PATTERNS)
    report.sampleRun = report.mode === 'samples'
    const files = names.map(name=>({path:name.split(sep).join('/'),size:statSync(join(folder,name)).size}))
    const concurrency = Number(process.env.WEKBGO_BULK_CONCURRENCY || 8)
    assert.ok(Number.isSafeInteger(concurrency) && concurrency >= 1 && concurrency <= 8, '批量视觉并发须为 1 至 8')
    report.count=files.length; report.bytes=files.reduce((n,f)=>n+f.size,0); report.settings={concurrency,maxTokens:8192,retries:2,timeout:180,images:true,scope:'scan'}
    const plan = await call('importPlan',{files})
    assert.equal(plan.entries.length,files.length)
    assert.ok(plan.entries.every(item=>item.state==='waiting'),'预检存在跳过项')
    const batch=plan.id, attempt=randomUUID()
    await call('importApprove',{batch,attempt,indexes:files.map((_,i)=>i)})
    for (const [index,file] of files.entries()) {
      const {id}=await call('upload',{mode:'start',batch,index,name:file.path,size:file.size})
      const fd=openSync(join(folder,names[index]),'r'), buffer=Buffer.allocUnsafe(192*1024), digest=createHash('sha256')
      let offset=0
      try {
        for (;;) {
          const size=readSync(fd,buffer,0,buffer.length,null)
          if (!size) break
          const chunk=buffer.subarray(0,size)
          digest.update(chunk)
          await call('upload',{mode:'append',id,offset,data:chunk.toString('base64')})
          offset+=size
        }
      } finally {closeSync(fd)}
      assert.equal(offset,file.size,'上传期间源文件大小变化')
      const saved=await call('upload',{mode:'finish',id,revision:digest.digest('hex')})
      assert.ok(saved.path && saved.revision)
      if(index%10===9 || index===files.length-1) console.log('批量上传',index+1,'/',files.length)
      await sampleMemory()
    }
    report.uploadSeconds=Math.round((Date.now()-Date.parse(report.started))/1000)
    persist()
    await call('importStart',{batch,attempt})
    const recorded=new Set()
    let lastProgress=0
    for (;;) {
      const state=await call('importState')
      assert.equal(state.id,batch)
      if(state.recognition) await call('recognitionDecision',{batch,token:state.recognition.token,choice:'once'})
      for(const row of state.entries) {
        if(['waiting','queued','running'].includes(row.state) || recorded.has(row.index)) continue
        const job=row.jobId ? await call('kb_inspect',{jobId:row.jobId}) : null
        const figures=job?.revision && ['done','review'].includes(row.state) ? (await call('figures',{path:job.path,revision:job.revision})).figures : []
        report.files.push({index:row.index,path:row.path,state:row.state,reason:row.reason,error:row.error,job,
          figures:figures.map(({id,page,status,box,crop})=>({id,page,status,box,crop}))})
        recorded.add(row.index);persist()
        console.log('批量解析',recorded.size,'/',files.length,row.state,'页',job?.report?.pages || 0,'调用',job?.calls || 0,'复核',job?.report?.review?.length || 0)
      }
      await sampleMemory()
      if(Date.now()-lastProgress>60000) {
        lastProgress=Date.now();const job=await call('status');
        report.current={index:state.entries.find(r=>r.state==='running')?.index,stage:job.stage,done:job.done,total:job.total,calls:job.calls,requests:job.requests};persist()
        console.log('当前任务',JSON.stringify(report.current))
      }
      if(!state.running) break
      await delay(1000,undefined,{signal})
    }
    report.finishedImport=new Date().toISOString()
    if(!report.sampleRun) await verifyBulkBusiness(ctx,anchor,call,report,persist,signal)
    else await verifySamples(ctx,anchor,call,report,persist,signal,report.files)
    persist()
    assert.equal(report.files.length,files.length)
    assert.equal(report.summary.failed,0,'存在导入失败，见逐文件结果')
    report.state='complete';persist();console.log('真实批量结果',JSON.stringify(report.summary))
  } catch(error) {report.state='failed';report.failure={name:error.name,message:error.message};persist();throw error}
  finally {cleanup()}
}

export async function verifyBulkBusiness(ctx,anchor,call,report,persist,signal) {
    for(const [prefix,query] of Object.entries(cases)) for(const mode of ['keyword','hybrid']) {
      try {
        const {results}=await call('kb_search',{query,mode,limit:10})
        const rank=results.findIndex(hit=>hit.path.includes(prefix))+1
        report.retrieval.push({prefix,query,mode,rank,reranked:results.some(hit=>hit.channels?.includes('rerank')),
          hits:results.map(({path,page,channels})=>({path,page,channels}))});persist()
        console.log('批量召回',prefix,mode,rank)
      } catch(error) {report.retrieval.push({prefix,query,mode,error:error.message});persist()}
    }
    for(const sample of [
      {question:'请检索当前知识库中 Flixborough 事故的调查资料，说明事故发生的关键经过和直接原因，并引用文件路径与页码。只依据检索证据回答。',source:'HSE17_',expected:[/Flixborough/i,/页|page/i,/环己烷|cyclohexane/i,/旁路|旁通|by-?pass/i]},
      {question:'请查阅当前知识库中 Grangemouth 加氢裂化装置事故，概括发生了什么以及主要教训，引用文件路径和页码。只依据资料回答。',source:'HSE09_',expected:[/Grangemouth/i,/页|page/i,/低压|low.pressure|V306/i,/高压|high.pressure/i]},
    ]) {
      try {report.conversations.push({question:sample.question,state:'passed',...await testOnlineConversation(ctx,anchor,call,{...sample,signal})})}
      catch(error) {report.conversations.push({question:sample.question,state:'failed',error:error.message,trace:error.trace})}
      persist()
    }
    assert.equal(report.conversations.filter(row=>row.state==='failed').length,0,'真实对话未全部通过')
    assert.ok(report.retrieval.every(row=>!row.error && row.rank>0 && row.rank<=5),'存在未进入前五位的目标资料')
    assert.ok(report.retrieval.filter(row=>row.mode==='hybrid').every(row=>row.reranked),'混合检索未全部执行重排')
}

// 复用完整批次的隔离快照，逐项验证，避免重新发送已经成功的页面。
export async function testBulkVerification(ctx,anchor) {
  const {cleanup}=await installVisionAdapter(ctx,anchor)
  const signal=AbortSignal.timeout(30*60*1000)
  const handler=ctx.get('connection').createSharedFetchHandler('/api')
  const report={started:new Date().toISOString(),retrieval:[],conversations:[],state:'running'}
  const persist=()=>writeFileSync(process.env.WEKBGO_BULK_REPORT,JSON.stringify(report,null,2))
  let session
  async function call(op,args={},consent) {
    signal.throwIfAborted()
    const response=await handler.fetch(new Request('http://localhost/api/wekbgo-harness',{
      method:'POST',headers:{'Content-Type':'application/json'},signal:AbortSignal.any([signal,AbortSignal.timeout(300000)]),
      body:JSON.stringify({op,args,session,consent}),
    }),{principal:{kind:'owner'}})
    const value=await response.json()
    if(!response.ok || value.error) throw new Error(op+' '+(value.error || response.status))
    if(value.targets) return call(op,args,value.token)
    return value.data ?? value
  }
  try {
    session=(await call('librarySession')).instance
    if (process.env.WEKBGO_BULK_SOURCE_REPORT) {
      report.sourceReport = process.env.WEKBGO_BULK_SOURCE_REPORT
      const baseline = JSON.parse(readFileSync(report.sourceReport,'utf8'))
      assert.equal(baseline.state,'complete','样本解析报告尚未完成')
      assert.ok(baseline.files.length && baseline.files.length <= 8, '边界样本数无效')
      await verifySamples(ctx,anchor,call,report,persist,signal,baseline.files)
    } else if (process.env.WEKBGO_RETRY_REPORT) {
      const baseline = JSON.parse(readFileSync(process.env.WEKBGO_RETRY_REPORT,'utf8'))
      await retryFailures(call,report,persist,signal,baseline.files)
    }
    else await verifyBulkBusiness(ctx,anchor,call,report,persist,signal)
    report.state='complete';persist()
  } catch(error) {report.state='failed';report.failure={name:error.name,message:error.message};persist();throw error}
  finally {cleanup()}
}

async function verifySamples(ctx,anchor,call,report,persist,signal,files) {
    for(const file of files) {
      const path=file.path
      const query=path.split('/').at(-1).replace(/[.]pdf$/i,'').replace(/^CSB_[^_]+_/i,'').replace(/[_-]+/g,' ').replace(/\s+/g,' ').trim()
      for(const mode of ['keyword','hybrid']) {
        const {results}=await call('kb_search',{query,mode,limit:10})
        const rank=results.findIndex(row=>row.path.endsWith(path) && row.page>0)+1
        report.retrieval.push({query,target:path,mode,rank,reranked:results.some(row=>row.channels?.includes('rerank')),hits:results.map(({path,page,channels,kind})=>({path,page,channels,kind}))})
        persist()
        assert.ok(rank>0 && rank<=5,'样本目标文件未进入前五位：'+path+' '+mode)
        if(mode==='hybrid') assert.ok(results.some(row=>row.channels?.includes('rerank')),'混合检索未执行重排：'+path)
      }
    }
    for(const file of files.slice(0,2)) {
      const title=file.path.split('/').at(-1).replace(/[.]pdf$/i,'').replace(/^CSB_[^_]+_/i,'').replace(/[_-]+/g,' ').trim()
      const sample={question:'请检索当前知识库中的事故报告“'+title+'”，概述报告记录的事故类型和调查结论，并引用资料文件名和页码。只依据检索资料回答。',source:file.path,expected:[/页|page/i]}
      try {report.conversations.push({target:file.path,state:'passed',...await testOnlineConversation(ctx,anchor,call,{...sample,signal})})}
      catch(error) {report.conversations.push({target:file.path,state:'failed',error:error.message,trace:error.trace})}
      persist()
    }
    assert.equal(report.conversations.filter(row=>row.state==='failed').length,0,'边界样本真实对话未全部通过')
    assert.ok(report.retrieval.every(row=>row.rank>0 && row.rank<=5 && (row.mode!=='hybrid' || row.reranked)),'边界样本检索验收失败')
}

// 整件失败时复用已保存的断点，其余文件只重试明确失败的裁图。
export async function retryFailures(call, report, persist, signal, files) {
  async function runImport(args) {
    let job = await call('kb_import',args)
    while (job.state === '进行中') {
      await delay(500,undefined,{signal})
      job = await call('status')
    }
    assert.equal(job.revision,args.revision)
    assert.equal(job.path,args.path)
    return job
  }
  report.recovered = []
  report.documents = []
  report.files = files
  for (const file of files) {
    const {path,revision} = file.job || {}
    if (file.state === 'failed') {
      const record = {path,revision,previous:file.error?.code}
      report.documents.push(record)
      try {
        assert.ok(path && revision,'缺少原文件版本')
        const job = await runImport({path,revision})
        Object.assign(record,{state:job.state,cached:job.cached,calls:job.calls,pages:job.report?.pages,indexed:job.report?.indexedPages})
        assert.ok(['已完成','待复核'].includes(job.state) && record.indexed>0,'整件重试后无有效索引')
        const {figures} = await call('figures',{path,revision})
        assert.ok(figures.every(f=>f.status!=='failed'),'重试后仍有失败图片')
      } catch(error) { record.error=error.message }
      persist()
      continue
    }
    if (!path || !revision) continue
    const figures = file.figures || (await call('figures',{path,revision})).figures
    const targets = figures.filter(f=>f.status==='failed')
    for (const {id,page} of targets) {
      const record={revision,id,page,path}
      report.recovered.push(record)
      try {
        const before = (await call('figures',{path,revision})).figures
        const old = before.find(f=>f.id===id)
        assert.equal(old?.status,'failed')
        const original = (await call('figureImage',{path,revision,figure:id})).image
        const job = await runImport({path,revision,supplement:true,figure:id})
        Object.assign(record,{calls:job.calls,requests:job.requests,indexed:job.report?.indexedPages,state:job.state,failure:job.failure})
        assert.ok(['已完成','待复核'].includes(job.state))
        assert.ok(job.calls>=1 && job.calls<=3)
        const after=(await call('figures',{path,revision})).figures
        const other=f=>f.id!==id
        assert.ok(JSON.stringify(before.filter(other))===JSON.stringify(after.filter(other)),'其他图片变更')
        const current=after.find(f=>f.id===id)
        record.status=current.status
        record.issue=current.issue
        assert.ok(original===(await call('figureImage',{path,revision,figure:id})).image,'裁图变更')
        assert.deepEqual(current.box,old.box)
        assert.ok(current.description?.length,'未能获取描述')
        if(current.status==='ready') {
          const query=current.description.slice(0,65)
          for (const mode of ['keyword','hybrid']) {
            const {results}=await call('kb_search',{query,mode,limit:10})
            record[mode]=results.findIndex(r=>r.path===path && r.attachment===id && r.page===page)+1
          }
          assert.ok(record.hybrid>0 && record.keyword>0,'图片未召回')
        }
      } catch(error) { record.error=error.message }
      persist()
      console.log('失败图片复验',JSON.stringify(record))
    }
  }
  const checked = [...report.documents,...report.recovered]
  report.summary={failedFiles:report.documents.length,failedFigures:report.recovered.length,recoveredFigures:report.recovered.filter(row=>row.status==='ready' && !row.error).length,figuresReviewed:report.recovered.filter(row=>row.status==='review').length}
  assert.ok(checked.length && checked.every(row=>!row.error),'失败文件或图片未全部完成复验')
}
