import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { createVisionRuntime, executeVision, requestDefaults } from '../lib/visionRequest.js'

// 使用相同图表的两种编码，验证真实服务与插件共用请求路径。
assert.ok(process.env.WEKBGO_TEST_AI_KEY && process.env.WEKBGO_SMART_FIXTURES)
for (const [file, mime] of [['chart.png', 'image/png'], ['chart.jpg', 'image/jpeg']]) {
  const data = await readFile(join(process.env.WEKBGO_SMART_FIXTURES, file))
  const states = []
  const host = {
    visionRuntime: createVisionRuntime({ ...requestDefaults, visionConnection: 'compatible',
      visionUrl: process.env.WEKBGO_TEST_AI_URL, visionModel: 'Qwen4-35B-A3B', visionCredential: 'test', visionRetries: 0 }),
    credentials: { resolve: async () => ({ value: process.env.WEKBGO_TEST_AI_KEY }) },
    attachments: { readImage: async () => ({ data }) },
  }
  const start = performance.now()
  const result = await executeVision(host, { signal: AbortSignal.timeout(180000), maxTokens: 512,
    messages: [{ role: 'user', content: [{ type: 'text', text: '用中文说明图片的横轴、纵轴、折线颜色与变化趋势。只依据图片回答。' },
      { type: 'image', attachment: { mediaType: mime } }] }] }, state => states.push(state))
  assert.match(result.raw, /时间|Time/i)
  assert.match(result.raw, /压力|Pressure/i)
  assert.match(result.raw, /蓝|blue/i)
  assert.match(result.raw, /升|增|上/)
  assert.match(result.raw, /降|减|下/)
  assert.ok(states.some(state => state.usage?.inputTokens > 0))
  console.log('真实图像格式验证通过', JSON.stringify({ mime, milliseconds: Math.round(performance.now() - start),
    usage: states.find(state => state.usage)?.usage, thinking: states.find(state => state.thinking)?.thinking }))
}
