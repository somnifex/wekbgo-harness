// 在已安装本地 OCR 的 Python 环境中生成扫描件和带文字层的对照样张。
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { join } from 'node:path'
import { environment, defaults } from '../lib/config.js'
import { startWorker } from '../lib/worker.js'

const root = await mkdtemp(join(import.meta.dirname, 'vault-'))
let worker
try {
  execFileSync(process.env.WEKBGO_PYTHON || 'python', ['-I', '-B', '-c', [
    'import pymupdf as pdf, sys, io',
    'from PIL import Image, ImageDraw, ImageFont',
    'im = Image.new("RGB", (1600, 960), "white")',
    'font = ImageFont.truetype(sys.argv[2], 76)',
    'ImageDraw.Draw(im).text((120, 260), "压力容器安全检查", font=font, fill="black")',
    'data=io.BytesIO();im.save(data, format="PNG")',
    'd=pdf.open()',
    'for searchable in [False, True]:',
    '    p=d.new_page(width=800,height=480)',
    '    p.insert_image(p.rect,stream=data.getvalue())',
    '    if searchable: p.insert_text((60,180),"压力容器安全检查",fontsize=38,fontname="china-s",render_mode=3)',
    'd.save(sys.argv[1])',
  ].join('\n'), join(root, '扫描.pdf'), process.env.OCR_TEST_FONT || 'C:/Windows/Fonts/msyh.ttc'], { windowsHide: true })
  worker = await startWorker(await environment({}, { ...defaults, root, parser: 'local' }))
  const path = '扫描.pdf'
  const result = await worker.request('kb_import', { path })
  assert.equal(result.pages, 2)
  assert.ok(!result.review?.length)
  for (const page of [1, 2]) {
    const { content, details } = await worker.request('kb_read', { path, page, details: true })
    assert.equal(content.replaceAll(' ', '').match(/压力容器安全检查/g)?.length, 1)
    assert.ok(details.regions[0].box.length === 4)
    if (page === 1) assert.ok(details.regions[0].confidence >= 0.75)
  }
  const { results } = await worker.request('kb_search', { query: '压力容器' })
  assert.ok(results.some(row => row.page === 1))
  console.log('离线中文扫描、文字层消重与检索通过')
} finally {
  worker?.dispose()
  await rm(root, { recursive: true, force: true, maxRetries: 8 })
}
