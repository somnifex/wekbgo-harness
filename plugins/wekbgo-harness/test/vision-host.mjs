import assert from 'node:assert/strict'
import { defaults, environment } from '../lib/config.js'
import { createJobs, estimate } from '../lib/jobs.js'
import { startWorker } from '../lib/worker.js'
import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { probeVision, visionImport, restrictReview } from '../lib/vision.js'

// 使用同一份真实 PDF 和 DSH 调用链，只有模型输出由受控适配器生成。
export async function testPdfRoutes(ctx, anchor, dir) {
  const { LlmAdapter } = await import(anchor + '/dsh-llm/lib/index.js')
  const provider = 'pdf-test', model = 'local-pdf', path = 'source.pdf'
  const original = readFileSync(join(dir, path))
  const file = join(process.cwd(), 'pdf-vault', path)
  mkdirSync(join(process.cwd(), 'pdf-vault'), { recursive: true })
  writeFileSync(file, original)
  const modes = { original: ['text','image','pdf','wekbgo-pdf-v1'], image: ['text','image','pdf'], text: ['text'] }
  let mode = 'original', decision = 'rejected', change = false, malformed = false
  const seen = [], reasons = []
  class PdfAdapter extends LlmAdapter {
    async resolveModel() { return { provider, id: model, name: model, inputModalities: modes[mode] } }
    async listModels() { return [await this.resolveModel()] }
    async *stream(options) {
      seen.push(mode)
      const blocks = options.messages[0].content
      const instruction = blocks[0].text
      let result
      if (mode === 'original') {
        assert.equal(options.wekbgoPdf.mediaType, 'application/pdf')
        assert.deepEqual(Buffer.from(options.wekbgoPdf.data, 'base64'), original)
        assert.equal(blocks.length, 1)
        const binding = instruction.match(/"binding":"([a-f0-9-]+)"/)[1]
        result = { binding, pages: [1,2].map(page => ({ page, text: 'Inspection pump ' + page, review: false })) }
        if (malformed) result.pages.pop()
      } else {
        assert.equal(mode, 'image')
        assert.equal(options.wekbgoPdf, undefined)
        assert.equal(blocks[1].type, 'image')
        const page = Number(instruction.match(/当前页码 (\d+)/)[1])
        result = { binding: instruction.split('binding=')[1], page, text: 'Inspection pump ' + page, review: false }
      }
      const text = JSON.stringify(result)
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'text-delta', index: 0, text }
      yield { type: 'block-end', index: 0, block: { type: 'text', text } }
      yield { type: 'usage', usage: { inputTokens: 35, outputTokens: 24 } }
      yield { type: 'finish', reason: { kind: 'stop' } }
    }
  }
  const unregister = ctx.get('llm').registerAdapter([provider], new PdfAdapter())
  const { agent } = await ctx.get('agents').create({ sessionId: 'session-' + crypto.randomUUID(),
    meta: { cwd: process.cwd() }, agentOptions: { provider, model } })
  await agent.whenIdle()
  ctx.on('approval/request', async request => {
    reasons.push(request.reason)
    if (change) writeFileSync(file, Buffer.concat([original, Buffer.from(' ')]))
    return decision
  })
  const run = async (op, args) => JSON.parse(await ctx.get('tools').getRegistration(op).execute(args, {
    agent, signal: AbortSignal.timeout(60000), callId: crypto.randomUUID(),
  }))
  agent.session.append('turn/start', { turn: 1 })
  try {
    const load = () => run('kb_import', { path })
    await assert.rejects(load(), /未获批准/)
    assert.match(reasons.at(-1), /发送完整 PDF 原件/)
    assert.match(reasons.at(-1), /调用 1 次/)
    assert.doesNotMatch(reasons.at(-1), /页图/)
    decision = 'allowed-once'
    change = true
    await assert.rejects(load(), /冲突|知识库操作失败/)
    assert.equal(seen.length, 0)
    writeFileSync(file, original)
    change = false
    malformed = true
    await assert.rejects(load(), /转录结果/)
    malformed = false
    for (mode of Object.keys(modes)) {
      const report = await load()
      assert.ok(report.indexed)
      assert.equal(report.calls, { original: 1, image: 2, text: 0 }[mode])
      assert.equal(report.outputTokens, report.calls * 24)
      assert.deepEqual(report.usage, { inputTokens: report.calls * 35, outputTokens: report.calls * 24, inputReports: report.calls, outputReports: report.calls })
      assert.match(reasons.at(-1), { original: /发送完整 PDF 原件/, image: /页图/, text: /本地解析/ }[mode])
      assert.match((await run('kb_read', { path, page: 2 })).content, /Inspection pump 2/)
    }
    if (process.env.WEKBGO_TEST_OCR) {
      mode = 'text'
      copyFileSync(join(dir, 'scan.pdf'), file)
      const scan = await load()
      assert.equal(scan.calls, 0)
      assert.ok(scan.indexed)
      const page = await run('kb_read', { path, page: 1, details: true })
      assert.match(page.content.replaceAll(' ', ''), /压力容器安全检查/)
      assert.ok(page.details.regions[0].confidence >= 0.75)
      console.log('纯文字会话扫描页本地 OCR 通过')
    }
    assert.deepEqual(seen, ['original','original','image','image'])
    console.log('DSH 原件、页图、本地文字、拒绝、原件变化和漏页通过')
  } finally {
    agent.session.append('turn/end', { turn: 1, reason: { kind: 'completed' } })
    unregister()
  }
}

async function testWideTable(host, config, dir, agent, signal) {
  const root = join(process.cwd(), 'wide-vault')
  mkdirSync(root)
  const path = 'wide.pdf'
  copyFileSync(join(dir, path), join(root, path))
  const settings = { ...defaults, ...config, root, parseAll: true, outputBudget: 8192, reviewPreset: '' }
  const worker = await startWorker(await environment(host, settings))
  const jobs = createJobs(settings, async () => worker, host)
  try {
    const { info } = await estimate(settings, 'kb_import', { path }, (op, args) => worker.request(op,args))
    assert.equal(info.pages, 1)
    const run = () => jobs.start('kb_import', { path, revision: info.revision }, info, { agent, signal })
    const report = await run()
    console.log('宽表', report.engine, report.calls, report.review)
    assert.equal(report.calls, 2)
    assert.ok(report.indexed)
    const read = await worker.request('kb_read', { path, page: 1 })
    const rows = read.content.trim().split('\n').filter(row => !row.includes('---')).map(row => row.split('|').slice(1,-1).map(c => c.trim()))
    assert.deepEqual(rows, [
      ['Site','Units','Value (USD)','Rate','Year','Status'],
      ['Harbor','12','-48.20','18%','2025','Pending'],
      ['Valley','','96.10','25%','2026','Approved'],
    ])
    const hit = await worker.request('kb_search', { query: 'Harbor' })
    assert.equal(hit.results[0].page, 1)
    const replay = await run()
    assert.equal(replay.calls, 0)
    assert.equal(replay.cacheHits, 1)
    console.log('宽表分区、逐格回读、检索和复用通过')
  } finally { await jobs.close(); worker.dispose() }
}

// 只在隔离档案中运行，输入为本测试生成的固定样张。
export async function testVision(ctx, agent, anchor, dir) {
  const { LlmAdapter } = await import(anchor + '/dsh-llm/lib/index.js')
  const provider = 'local-test', model = 'vision', signal = AbortSignal.timeout(390000)
  const host = Object.fromEntries(['llm', 'subagents', 'agentPresets', 'attachments'].map(k => [k, ctx.get(k)]))
  let calls = 0, children = 0, controlled = true, transcription
  host.restrictReview = id => restrictReview(ctx,id)
  const service = host.subagents
  host.subagents = {
    getProvider: id => service.getProvider(id),
    capacityOf: parent => service.capacityOf(parent),
    async startActivation(spec) {
      const child = await service.startActivation(spec)
      children++
      return child
    },
  }
  class LocalAdapter extends LlmAdapter {
    imageRequestTarget(provider, model, image) {
      const target = super.imageRequestTarget(provider, model, image)
      const ratio = Math.min(1, 1200 / Math.max(image.width, image.height))
      return { ...target, width: Math.round(image.width * ratio), height: Math.round(image.height * ratio) }
    }
    async resolveModel() { return { provider, id: model, name: model, inputModalities: ['text','image'], context: {contextWindow:4096} } }
    async listModels() { return [await this.resolveModel()] }
    async *stream(options) {
      calls++
      assert.equal(options.provider, provider)
      assert.equal(options.model, model)
      assert.equal(options.tools?.length || 0, 0)
      const blocks = options.messages.find(m => m.content.some(b => b.type === 'image')).content
      const image = blocks.find(b => b.type === 'image')
      assert.ok(Math.max(image.attachment.width, image.attachment.height) <= 1200)
      const { data } = await host.attachments.readImage(image.attachment, signal)
      const content = [{ type: 'text', text: blocks.filter(b => b.type === 'text').at(-1).text },
        { type: 'image_url', image_url: { url: 'data:image/png;base64,' + Buffer.from(data).toString('base64') } }]
      let text, usage = {prompt_tokens: 64, completion_tokens: 32}
      if (controlled) {
        const binding = content[0].text.split('binding=')[1]
        text = binding ? JSON.stringify({page:1,text:'| Item | Count | Cost (USD) |',review:false,binding}) : 'PASS'
      } else {
        const response = await fetch('http://127.0.0.1:48765/v1/chat/completions', {
          method: 'POST', signal, redirect: 'error', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ model, messages: [{ role: 'user', content }], max_tokens: Math.min(options.maxTokens, 512), temperature: 0 }),
        })
        const result = await response.json()
        const choices = result.choices
        usage = result.usage
        text = choices[0].message.content
        if (choices[0].finish_reason !== 'stop') console.log('输出截断', text.slice(0,450))
        assert.equal(choices[0].finish_reason, 'stop')
      }
      if (content[0].text.includes('binding=')) transcription = JSON.parse(text.trim().replace(/^```(?:json)?\s*([\s\S]*?)\s*```$/i, '$1'))
      console.log('视觉响应', text.slice(0,450))
      yield { type: 'block-start', index: 0, blockType: 'text' }
      yield { type: 'text-delta', index: 0, text }
      yield { type: 'block-end', index: 0, block: {type:'text',text} }
      yield { type: 'usage', usage: {inputTokens: usage.prompt_tokens, outputTokens: usage.completion_tokens} }
      yield { type: 'finish', reason: {kind:'stop'} }
    }
  }
  const unregister = host.llm.registerAdapter([provider], new LocalAdapter())
  const reviewPreset = 'wekbgo-review'
  const release = await host.agentPresets.register({id:reviewPreset, plugins:[]})
  try {
    const config = { parser:'vlm', parseBudget:4, outputBudget:1536, visionProvider:provider, visionModel:model, reviewPreset }
    async function sample(name, parser = 'vlm') {
      const image = readFileSync(join(dir, name + '.png')).toString('base64')
      let chart = false
      if (name === 'bars' || name === 'chart') {
        const root = join(process.cwd(), name + '-vault')
        mkdirSync(root)
        const path = name + '.png'
        copyFileSync(join(dir, path), join(root, path))
        const worker = await startWorker(await environment(host, { ...defaults, ...config, root }))
        try {
          const frame = await worker.request('kb_preview', { path, page: 1, mode: 'tiles' })
          assert.equal(frame.chart, true)
          chart = frame.chart
        } finally { worker.dispose() }
      }
      let counted = 0
      const before = calls
      const result = await visionImport(host, {...config,parser}, {agent,signal,jobId:name},
        () => ({page:1,pages:1,revision:name,image,complex:true,chart}),name+'.png',name,
        {progress: event => { counted += event.calls || 0 }})
      console.log('样张',name,counted,children,JSON.stringify(result).slice(0,420))
      assert.equal(calls - before,counted)
      return result
    }
    const reviewed = await sample('table')
    assert.equal(children,1)
    assert.equal(calls,2)
    assert.equal(reviewed.pages[0].review,false)
    assert.equal(service.capacityOf(agent).running,0)
    if (!['live','wide','pages','charts'].includes(process.argv[4])) return
    controlled = false
    if (process.env.WEKBGO_PYTHON && ['live','wide'].includes(process.argv[4])) await testWideTable(host, config, dir, agent, signal)
    if (process.argv[4] === 'wide') return
    assert.ok(await probeVision(host, {provider,model}, signal))
    const samples = process.argv[4] === 'charts' ? ['bars','chart'] : ['columns','hidden','formula','ambiguous','bars','chart','table']
    for (const name of samples) {
      const result = await sample(name)
      const page = result.pages[0]
      if (page.review) assert.deepEqual(page, { page: 1, review: true })
      if (name === 'columns') {
        assert.match(transcription.text, /Intake.*Valve A open.*24 L\/min.*Outlet.*Pump B off.*8 kPa/s)
        assert.equal(transcription.text.match(/\[1\]/g)?.length, 2)
        assert.match(transcription.text, /Intake measured at noon/)
        if (!page.review) assert.equal(page.text, transcription.text)
      }
      if (name === 'bars' || name === 'chart') {
        assert.match(transcription.x, /^Time\s*\(s\)$/i)
        assert.match(transcription.y, /^Pressure\s*\(kPa\)$/i)
        assert.equal(transcription.legend, name === 'bars' ? 'Pump A' : 'A')
        assert.doesNotMatch(page.text || '', /\d/)
      }
      if (name === 'formula') {
        assert.match(transcription.text, /E\s*=\s*mc(?:²|\^\{?2\}?).*12/)
        if (!page.review) assert.match(page.text, /^\$\$E\s*=\s*mc\^\{?2\}?\$\$ \(12\)$/)
      }
      if (name === 'hidden' || name === 'ambiguous') assert.deepEqual(page, { page: 1, review: true })
    }
    const result = await sample('table', 'mineru')
    assert.ok(result.layouts[0].blocks.length)
  } finally { await release(); unregister() }
}
