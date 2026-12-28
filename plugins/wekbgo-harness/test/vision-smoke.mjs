// npm pack 后执行。使用本地合成 PDF 和受控模型响应，不访问外部服务。
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { join } from 'node:path'
import { environment, defaults } from '../lib/config.js'
import { startWorker } from '../lib/worker.js'
import { createJobs, estimate } from '../lib/jobs.js'

const root = await mkdtemp(join(import.meta.dirname, 'vault-'))
const path = '混合.pdf'
const config = { ...defaults, root, parser: 'vlm', visionProvider: 'test', visionModel: 'synthetic' }
let worker, calls = 0
const host = {
  attachments: { saveImage({ data, name }) {
    assert.equal(data.readUInt32BE(), 0x89504e47)
    assert.equal(name, 'page-2.png')
    return name
  } },
  llm: {
    resolveModelInfo: () => ({ inputModalities: ['image'] }),
    async *stream({ tools, messages }) {
      assert.deepEqual(tools, [])
      assert.equal(messages[0].content[1].type, 'image')
      calls++
      const reading = calls === 1 ? '错误读数 <51>' : '阀门试验 <15>'
      const text = '|Valve 0|||\n|---|---|---|\n|Valve 1|' + reading + ' MPa||\n|Valve 2|||'
      yield { type: 'text-delta', text: JSON.stringify({ binding: messages[0].content[0].text.split('binding=')[1], page: 2, text, review: false }) }
      yield { type: 'finish', reason: { kind: 'stop' } }
    },
  },
}
try {
  execFileSync(process.env.WEKBGO_PYTHON || 'python', ['-I', '-B', '-c', [
    'import pymupdf as pdf, sys',
    'doc = pdf.open()',
    'doc.new_page().insert_text((50, 60), "Inspection note")',
    'p = doc.new_page()',
    'for n in range(4):',
    '    p.draw_line((50,50+30*n),(350,50+30*n))',
    '    p.draw_line((50+100*n,50),(50+100*n,140))',
    '    if n < 3: p.insert_text((60,70+30*n), "Valve " + str(n))',
    'p.insert_text((175,100), "15 MPa")',
    'doc.save(sys.argv[1])',
  ].join('\n'), join(root, path)], { windowsHide: true })
  for (const attempt of [0, 1, 2]) {
    worker = await startWorker(await environment({}, config))
    const request = (op, args) => worker.request(op, args)
    const jobs = createJobs(config, async () => worker, host)
    const { info } = await estimate(config, 'kb_import', { path }, request)
    assert.equal(info.pages, 2)
    assert.equal(info.selected, 1)
    const { jobId, cacheHits, review } = await jobs.start('kb_import', { path, revision: info.revision }, info,
      { signal: AbortSignal.timeout(30000), agent: {} })
    assert.equal((await jobs.status(jobId)).state, '已完成')
    assert.equal(cacheHits, attempt === 2 ? 1 : 0)
    assert.equal(calls, attempt === 0 ? 1 : 2)
    assert.match((await request('kb_read', { path, page: 1 })).content, /Inspection/)
    if (attempt === 0) {
      assert.deepEqual(review, [2])
      const frame = await request('kb_preview', { path, revision: info.revision, page: 2, mode: 'original' })
      assert.ok(frame.image && frame.page === 2)
      assert.ok(!(await request('kb_search', { query: '错误读数' })).results.some(hit => hit.page === 2))
    } else {
      assert.match((await request('kb_read', { path, page: 2 })).content, /阀门试验 <15>/)
      assert.equal((await request('kb_search', { query: '阀门试验' })).results[0].page, 2)
    }
    await jobs.close()
    worker.dispose()
  }
  console.log('混合 PDF 预检、错误数值隔离、原页复核、重试、重启后断点复用及页码引用通过')
} finally {
  worker?.dispose()
  await rm(root, { recursive: true, force: true, maxRetries: 8 })
}
