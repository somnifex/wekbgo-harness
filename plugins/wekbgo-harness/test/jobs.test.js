import test from 'node:test'
import assert from 'node:assert/strict'
import { defaults } from '../lib/config.js'
import { createJobs, estimate } from '../lib/jobs.js'

function fixture(rejected = [], finish = 'stop', extra = {}) {
  const saved = new Map(), calls = []
  const request = async (op, args, signal, timeout, progress) => {
    signal?.throwIfAborted()
    if (op === 'kb_record') {
      if (args.mode === 'remove') return saved.delete(args.key)
      if (args.mode === 'put') saved.set(args.key, structuredClone(args.record))
      return structuredClone(saved.get(args.key))
    }
    if (op === 'kb_preview') return { image: 'iVBORw0KGgo=', pages: 3, revision: args.revision, page: args.page, complex: true }
    if (op === 'kb_import') {
      assert.deepEqual(args.pages, [])
      assert.deepEqual(args.pageRefs.map(v => v.page), [1,2,3])
      assert.ok(args.pageRefs.every(ref => saved.has(ref.key)))
      progress({ stage: '向量化', calls: 2, cached: 1 })
      return { indexed: true, pages: 3, review: rejected.splice(0), engine: 'dsh-vlm', ...extra }
    }
    throw Error(op)
  }
  const host = { attachments: { saveImage: ({ name }) => name }, llm: {
    resolveModelInfo: () => ({ inputModalities: ['image'] }),
    async *stream({ messages }) {
      const page = Number(messages[0].content[1].attachment.match(/[0-9]+/)[0])
      calls.push(page)
      yield { type: 'text-delta', text: JSON.stringify({ binding: messages[0].content[0].text.split("binding=")[1], page, text: '合成记录', review: false }) }
      yield { type: 'usage', usage: { outputTokens: 128 } }
      yield { type: 'finish', reason: { kind: finish } }
    },
  } }
  const create = options => createJobs({ ...defaults, parser: 'vlm', visionProvider: 'synthetic', visionModel: 'a', ...options }, async () => ({ request }), host)
  return { create, calls, saved }
}

test('图片定位问题与正文复核分开持久化并结算为待复核', async () => {
  const {create}=fixture([], 'stop', {figureReview:{2:'图片坐标无效'}})
  const jobs=create({})
  await jobs.start('kb_import',{path:'资料/图文.pdf',revision:'rev'},{pages:3},{agent:{}})
  const state=await create({}).status(jobs.snapshot().id)
  assert.equal(state.state,'待复核')
  assert.deepEqual(state.report.figureReview,{2:'图片坐标无效'})
  assert.deepEqual(state.report.review,[])
  assert.equal(state.report.indexed,1)
})

test('视觉断点在重启后仅补缺页，损坏、原件变化和模型变化使缓存失效', async () => {
  const { create, calls, saved } = fixture([3])
  const run = (jobs, revision = 'rev') => jobs.start('kb_import', { path: '资料/测试.pdf', revision }, { pages: 3 }, { signal: new AbortController().signal, agent: {} })
  const first = create({})
  await run(first)
  const id = first.snapshot().id
  assert.equal(first.snapshot().calls, 3)
  const second = create({})
  assert.equal((await second.status(id)).state, '待复核')
  assert.deepEqual((await second.status(id)).report.review, [3])
  const report = await run(second)
  assert.equal(report.cacheHits, 2)
  assert.equal(report.embedded, 2)
  assert.equal(report.reused, 1)
  assert.equal(report.outputTokens, 128)
  assert.deepEqual(report.usage, { inputTokens: 0, outputTokens: 128, inputReports: 0, outputReports: 1 })
  assert.deepEqual((await create({}).status(report.jobId)).usage, report.usage)
  assert.deepEqual(calls, [1,2,3,3])
  const corrupt = [...saved.values()].find(item => item.payload && JSON.parse(Buffer.from(item.payload,'base64')).page === 2)
  corrupt.sum = 'bad'
  assert.equal((await run(create({}))).cacheHits, 2)
  assert.equal(calls.at(-1), 2)
  assert.equal((await run(create({ visionModel: 'b' }))).cacheHits, 0)
  assert.equal((await run(create({}), 'changed')).cacheHits, 0)
  assert.ok(!JSON.stringify(await create({}).status()).includes('合成记录'))
})

test('截断后仍结算已上报用量，重启不丢失记录或复用失败页', async () => {
  const { create, calls } = fixture([], 'length')
  for (let attempt = 1; attempt <= 2; attempt++) {
    const jobs = create({})
    const task = jobs.start('kb_import', { path: '手册.pdf', revision: 'r' }, { pages: 3 }, { agent: {} })
    await assert.rejects(task, /输出不完整/)
    const state = await create({}).status(jobs.snapshot().id)
    assert.equal(state.state, '失败')
    assert.equal(state.calls, 1)
    assert.equal(state.outputTokens, 128)
    assert.equal(state.usage.outputReports, 1)
    assert.equal(state.usage.outputTokens, 128)
    assert.equal(calls.length, attempt)
    assert.equal(calls.at(-1), 1)
  }
})

test('解析错误保存已用次数与已知页码，不再设置文件级调用预算', async () => {
  for (const reviewPage of [7, undefined]) {
    const jobs = createJobs({ ...defaults, parser: 'mineru' }, async () => ({
      async request(op, args, signal, timeout, progress) {
        if (op === 'kb_record') return
        assert.equal(op, 'kb_import')
        progress({ stage: '解析', done: 6, total: 40, calls: 3 })
        throw Object.assign(new Error('页面解析失败'), { code: 'PARSE_FAILED', reviewPage })
      },
    }))
    await assert.rejects(jobs.start('kb_import', { path: '手册.pdf' }, { pages: 40 }), /页面解析失败/)
    const job = jobs.snapshot()
    assert.equal(job.state, '失败')
    assert.equal(job.error.page, reviewPage)
    assert.equal(job.calls, 3)
  }
})

test('重建前比较目标卷的实际可用空间，空间不足时停止', async () => {
  const config = { ...defaults, root: process.cwd() }
  const check = disk => estimate(config, 'kb_reindex', {}, async op => {
    assert.equal(op, 'kb_preflight')
    return { disk, size: 512, documents: 1 }
  })
  await assert.rejects(check(Number.MAX_SAFE_INTEGER), /索引空间不足/)
  assert.equal((await check(512)).info.documents, 1)
})

test('提交和取消同时发生时按原生事务结果结算，重入只运行一次', async () => {
  let release, runs = 0
  const jobs = createJobs(defaults, async () => ({ request(op) {
    if (op === 'kb_record') return null
    runs++
    return new Promise(resolve => { release = resolve })
  } }))
  const task = jobs.start('kb_reindex', {}, { documents: 2 })
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(task, jobs.start('kb_reindex', {}, { documents: 2 }))
  jobs.cancel(jobs.snapshot().id)
  release({ indexed: 2 })
  assert.equal((await task).indexed, 2)
  assert.equal(jobs.snapshot().state, '已完成')
  assert.equal(runs, 1)
})

test('导入预估尊重复杂页范围，缺少页数标为待核实', async () => {
  const preview = async (config, info) => (await estimate({ ...defaults, parser: 'vlm', ...config }, 'kb_import', { path: '报告.pdf' }, (_, args) => ({ size: 200, ...info, selected: args.confirm ? 5 : 2 }))).lines.join(' ')
  assert.match(await preview({}, { pages: 5 }), /增强 2 页/)
  assert.match(await preview({ parseAll: true }, { pages: 5 }), /增强 5 页/)
  assert.match(await preview({}, {}), /页数待核实/)
  assert.match(await preview({ parser: 'mineru', mineruMode: 'cloud' }, { pages: 205 }), /205 页/)
})

test('视觉复核固定提供方，受限预设走子代理，容量不足或预设携带工具时走无工具模型', async () => {
  const { visionImport } = await import('../lib/vision.js')
  for (const mode of ['child', 'disposeError', 'full', 'tools', 'partial', 'invalid', 'inherited', 'unknown', 'unrestricted', 'unsafe', 'manager']) {
    let disposed = 0, streams = 0, detached = 0
    const ctx = {
      llm: {
        resolveModelInfo: () => ({ inputModalities: ['image'] }),
        async *stream({ provider, model, tools, messages }) {
          assert.equal(provider, 'local'); assert.equal(model, 'synthetic'); assert.deepEqual(tools, [])
          const text = streams++ === 0 ? JSON.stringify({ binding: messages[0].content[0].text.split("binding=")[1], page:1, text:mode === 'unsafe' ? '\\input{data}' : '|区域|金额|',review:false}) : 'PASS'
          yield {type:'text-delta',text}
          if (mode !== 'invalid') yield {type:'finish',reason:{kind:'stop'}}
        },
      },
      restrictReview: mode === 'unrestricted' ? undefined : id => { assert.ok(id); return () => { detached++ } },
      agentPresets: { readDocument: async id => ({agentPreset:id,content:mode==='tools' ? '- id: shell' : '[]'}) },
      subagents: {
        getProvider: () => mode === 'unknown' ? undefined : ({ continuable:true, inheritsParentContext:mode==='inherited', capabilities:{agentPreset:true,agentOptions:true} }),
        capacityOf: () => ({running:mode==='full' ? 1 : 0,limit:1}),
        async startActivation({agentOptions,prompt,delivery}) {
          assert.deepEqual(agentOptions,{provider:'local',model:'synthetic',maxTokens:1024})
          assert.equal(prompt[1].type,'image'); assert.match(prompt[0].text,/表头/); assert.equal(delivery,'caller')
          return {result:Promise.resolve({stopReason:mode==='partial'?'error':'completed', output:[{type:'text',text:'PASS'}]}),dispose:()=>{disposed++; if(mode==='disposeError') throw new Error('释放失败')}}
        },
      },
      attachments:{saveImage:()=>({})},
    }
    const task=visionImport(ctx,{...defaults,parser:'vlm',reviewPreset:'review',visionProvider:'local',visionModel:'synthetic'},
      {agent:mode==='manager'?undefined:{},signal:new AbortController().signal},()=>({page:1,complex:true,pages:1,image:'iVBORw0KGgo=',revision:'r'}),'页.pdf')
    if(mode==='invalid'){ await assert.rejects(task,/未完成/);continue }
    const result = await task
    assert.equal(result.pages[0].review,['partial','unsafe'].includes(mode))
    assert.equal(disposed,['child','partial','disposeError'].includes(mode)?1:0)
    assert.equal(detached, disposed)
    assert.equal(streams,mode === 'unsafe' ? 1 : 2-disposed)
  }
})

test('版面缓存跳过已完成页，实际调用数随任务传给区域识别器', async () => {
  const { visionImport } = await import('../lib/vision.js')
  let unit = 'grid1000'
  const host = {
    attachments: { saveImage: () => ({}) },
    llm: {
      resolveModelInfo: () => ({inputModalities:['image']}),
      async *stream({ messages }) {
        const binding = messages[0].content[0].text.split('binding=')[1]
        const body = JSON.stringify({binding,page:1,unit,blocks:[{kind:'table',confidence:.94,box:[100,0,950,1000]}]})
        yield {type:'text-delta', text:'```json\n' + body + '\n```'}
        yield {type:'finish',reason:{kind:'stop'}}
      },
    },
  }
  const cache = new Map()
  const checkpoint = {load:k=>cache.get(k),put:(k,v)=>cache.set(k,v)}
  const image = 'iVBORw0KGgoAAAANSUhEUgAAAIAAAACA'
  const execute = () => visionImport(host,{...defaults,parser:'mineru',mineruLayout:'vision',visionModel:'image',visionProvider:'local'},
    {agent:{},signal:AbortSignal.timeout(1000)}, () => ({image,page:1,pages:1,complex:true,revision:'r'}),'表格.pdf','r',{checkpoint})
  const first = await execute(), next = await execute()
  assert.deepEqual(first.layouts[0].blocks[0].box,[0.1,0,0.95,1])
  assert.equal(first.layoutCalls,1)
  assert.equal(next.layoutCalls,0)
  assert.deepEqual(first.layouts,next.layouts)
  cache.clear()
  for (unit of [undefined, 'pixel', 'normalized']) await assert.rejects(execute(), /版面结果/)
})

test('单行公式保留编号和一层定界，遮挡和外部命令保留原件待复核', async () => {
  const { visionImport } = await import('../lib/vision.js')
  async function transcribe(text) {
    const ctx = {
      attachments: { saveImage: () => ({}) },
      llm: {
        resolveModelInfo: () => ({ inputModalities: ['image'] }),
        async *stream({ messages }) {
          const binding = messages[0].content[0].text.split('binding=')[1]
          yield { type: 'text-delta', text: JSON.stringify({ binding, page: 1, text, review: false }) }
          yield { type: 'finish', reason: { kind: 'stop' } }
        },
      },
    }
    const data = await visionImport(ctx, { ...defaults, parser: 'vlm', visionProvider: 'local', visionModel: 'image' },
      { agent: {}, signal: AbortSignal.timeout(1000) }, () => ({ image: 'iVBORw0KGgo=', page: 1, pages: 1, complex: true, revision: 'r' }), '页.pdf')
    return data.pages[0]
  }
  for (const text of ['E = mc² (12)', '$E = mc^{2}$ (12)', '$$E = mc^{2}$$ (12)', '\\[E = mc^{2}\\] (12)']) {
    assert.equal((await transcribe(text)).text, '$$E = mc^{2}$$ (12)')
  }
  for (const text of ['Flow ______', 'E = (12)', 'E = \\includegraphics{x}', '$$E = $x$ $$', 'E = \\input{a}']) {
    assert.deepEqual(await transcribe(text), { page: 1, review: true })
  }
  for (const text of ['Price = $20', '| E = mc² |', '正文 E = mc²']) assert.equal((await transcribe(text)).text, text)
})

test('本地对账失败只重试冲突页，保留其余页的断点', async () => {
  const { create, calls } = fixture([2])
  const run = () => create({}).start('kb_import', { path: '报告.pdf', revision: 'v1' }, { pages: 3 }, { agent: {} })
  assert.equal((await run()).cacheHits, 0)
  assert.equal((await run()).cacheHits, 2)
  assert.equal((await run()).cacheHits, 3)
  assert.deepEqual(calls, [1, 2, 3, 2])
})

test('管理页显式指定视觉模型，不依赖当前会话，历史任务可按路径和编号找回', async () => {
  const { create, calls } = fixture()
  const jobs = create({})
  const exec = { selected: { provider: 'synthetic', model: 'a' } }
  const { jobId } = await jobs.start('kb_import', { path: '设备.pdf', revision: 'rev' }, { pages: 3 }, exec)
  assert.deepEqual(calls, [1,2,3])
  assert.equal((await create({}).imports())[0].id, jobId)
  assert.equal((await create({}).status(jobId)).path, '设备.pdf')
})

test('会话撤权与关库分别结算为取消和中断，关库后拒绝新任务', async () => {
  for (const close of [true, false]) {
    const started = Promise.withResolvers()
    const ctl = new AbortController()
    const jobs = createJobs(defaults, async () => ({ async request(op, args, signal) {
      if (op === 'kb_record') return null
      started.resolve()
      await new Promise((resolve, reject) => signal.addEventListener('abort', () => reject(signal.reason), { once:true }))
    } }))
    const task = jobs.start('kb_reindex', {}, {}, { signal: ctl.signal })
    const failure = assert.rejects(task)
    await started.promise
    if (close) await jobs.close()
    else ctl.abort()
    await failure
    assert.equal(jobs.snapshot().state, close ? '已中断' : '已取消')
    if (close) assert.throws(() => jobs.start('kb_reindex', {}, {}), /停用/)
  }
})
