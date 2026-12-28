import { once } from 'node:events'
import { createServer } from 'node:http'

// The lifecycle test kills its own worker during the first table embedding.
const paused = new Set()
const indexed = new Map()
const waiting = new Map()
const vector = (width, text) => {
  const values = Array(width).fill(0)
  for (const ch of String(text)) values[ch.codePointAt(0) % width]++
  return values
}
createServer(async (req, res) => {
  const reply = (status, data) => {
    res.writeHead(status, { 'content-type': 'application/json' })
    res.end(JSON.stringify(data))
  }
  const path = req.url
  if (path.startsWith('/pause-') && path.endsWith('/gate')) {
    const key = path.replace('/gate', '/v1/embeddings')
    const release = waiting.get(key)
    if (req.method === 'POST') release?.()
    return reply(200, { waiting: Boolean(release) })
  }
  if (process.send && path === '/source.xml') {
    res.writeHead(200, { 'Content-Type': 'application/rss+xml' })
    return res.end('<rss version="2.0"><channel><title>Observatory</title><description>Tests</description><link>https://example.test</link></channel></rss>')
  }
  if (process.send && path === '/offline/list-engines') return reply(503, { error: 'private-error' })
  if (process.send && ['/initial/list-engines', '/new-reader/list-engines'].includes(path)) {
    return reply(200, { engines: [] })
  }
  if (!['Bearer fixture-a', 'Bearer fixture-b'].includes(req.headers.authorization)) return reply(401, {error:{message:'Invalid token'}})
  if (path.startsWith('/rotated/') && (req.headers.authorization !== 'Bearer fixture-b' || req.headers['x-fixture'] !== 'verified')) return reply(403, {})
  if (path === '/rank/models') return reply(404, {})
  if (path === '/denied/models') return reply(401, {})
  if (path.endsWith('/models')) return reply(200, { object:'list', data:[{id:'chat'}] })
  req.setEncoding('utf8')
  let raw = ''
  for await (const chunk of req) raw += chunk
  if (path === '/unavailable/audio/transcriptions') return reply(503, {error:{message:'unavailable'}})
  if (path.endsWith('/audio/transcriptions')) return reply(200, {text:'OK'})
  const body = JSON.parse(raw || '{}')
  const model = body.model || ''
  if (model.startsWith('probe-image-') && path.endsWith('/chat/completions')) {
    const image = body.messages.flatMap(m => m.content).find(part => part.type === 'image_url')
    const png = Buffer.from(image?.image_url?.url?.split(',')[1] || '', 'base64')
    if (png.length < 24 || png.toString('hex', 0, 8) !== '89504e470d0a1a0a' ||
        png.readUInt32BE(16) !== 64 || png.readUInt32BE(20) !== 64 || model === 'probe-image-reject') {
      return reply(400, { error: { message: 'image required' } })
    }
    const mode = model.slice('probe-image-'.length)
    if (mode === 'timeout') return
    if (mode === 'slow') await new Promise(resolve => setTimeout(resolve, 45000))
    const message = { role: 'assistant', content: mode === 'blank' ? ' ' : 'red' }
    if (mode === 'reasoning') Object.assign(message, { content: '', reasoning_content: 'red' })
    const finish_reason = ['length', 'incomplete'].includes(mode) ? mode : 'stop'
    return reply(200, { choices: [{ index: 0, message, finish_reason }] })
  }
  if (model === 'timeout') return setTimeout(() => reply(504, {}), 35000)
  if (model === 'compat' && 'max_tokens' in body) return reply(400, {error:{message:'unsupported max_tokens'}})
  if (model === 'malformed') return reply(200, {})
  if (/^error-[0-9]{3}$/.test(model)) return reply(Number(model.slice(6)), {error:{message:'model not found',code:'model_not_found'}})
  if (process.send && path.startsWith('/restart-')) {
    if (path.endsWith('/chat/completions')) {
      return reply(200, { choices: [{ index: 0, message: { role: 'assistant', content: '恢复后的表格索引' }, finish_reason: 'stop' }] })
    }
    if (path.endsWith('/embeddings') && raw.includes('恢复后的表格索引') && !paused.has(path)) {
      paused.add(path)
      process.send(path)
      return
    }
  }
  if (path.startsWith('/table/') && path.endsWith('/chat/completions')) {
    const prompt = body.messages.at(-1).content
    const schema = prompt.includes('Columns (1): 水位记录') && prompt.includes('Total rows: 2')
    const sample = prompt.match(/Sample data \(first 10 rows\):\n.*\n/u)?.[0] || ''
    const valid = schema && !prompt.includes('末行标记') && (model === 'exact'
      ? [...sample].length === 24000 && sample.includes('边界行') && !sample.includes('\uFFFD')
      : !sample && !prompt.includes('边界行'))
    const content = valid ? '样本符合预期' : JSON.stringify({ model, schema, sampleLength: [...sample].length,
      hasRow: prompt.includes('边界行'), hasTail: prompt.includes('末行标记'), length: [...prompt].length })
    return reply(200, { choices: [{ index: 0, message: { role: 'assistant', content }, finish_reason: 'stop' }] })
  }
  if (path.startsWith('/interrupted/') && path.endsWith('/chat/completions')) {
    return reply(200, { choices: [{ index: 0, message: { role: 'assistant', content: '{"summary":"不应发布的摘要"}' },
      finish_reason: model === 'budget' ? 'length' : 'INCOMPLETE' }] })
  }
  if (process.send && path === '/conflict/v1/chat/completions') {
    const first = !paused.has(model)
    if (first) {
      paused.add(model)
      const release = once(process, 'message', { signal: AbortSignal.timeout(30000) })
      process.send(model)
      if ((await release.catch(() => []))[0] !== model) return reply(504, {})
    }
    const content = JSON.stringify(model === 'late-questions'
      ? { questions: ['旧版记录来自哪个站点？'] }
      : { summary: first ? '旧版摘要' : '重新解析后的摘要' })
    return reply(200, { choices: [{ index: 0, message: { role: 'assistant', content }, finish_reason: 'stop' }] })
  }
  if (path.startsWith('/document/') && path.endsWith('/chat/completions')) {
    const content = JSON.stringify(model === 'questions'
      ? { questions: ['潮汐在哪里记录？', '测量周期多长？', '超出数量的问题？'] }
      : { summary: '验潮站记录每日水位变化。' })
    return reply(200, { choices: [{ index: 0, message: { role: 'assistant', content }, finish_reason: 'stop' }] })
  }
  if (path.startsWith('/wiki/') && path.endsWith('/chat/completions')) {
    const content = body.response_format
      ? JSON.stringify({ entities: [], concepts: [], citations: {}, new_slugs: [], assignments: [] })
      : 'SUMMARY: 潮位由沿岸验潮站记录。\n\n## 观测记录\n\n潮位随时间变化。'
    return reply(200, { choices: [{ index: 0, message: { role: 'assistant', content }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 9, completion_tokens: 6, total_tokens: 15 } })
  }
  if (path.endsWith('/chat/completions')) return reply(200, {choices:[{index:0,message:{role:'assistant',content:'OK'},finish_reason:'stop'}]})
  if (path.endsWith('/embeddings')) {
    if (raw.includes('E2E_REJECT_VECTOR')) return reply(400, { error: { message: 'invalid embedding input' } })
    if (model === 'native' && 'dimensions' in body) return reply(400, {})
    const width = model === 'empty' ? 0 : model === 'fixed' ? 768 : body.dimensions || 768
    const items = Array.isArray(body.input) ? body.input : [body.input]
    if (path.startsWith('/pause-')) {
      await new Promise(resolve => {
        const timer = setTimeout(resolve, 90000)
        waiting.set(path, () => { clearTimeout(timer); resolve() })
      })
      waiting.delete(path)
    }
    if (path.startsWith('/reject-window-')) {
      const count = indexed.get(path) || 0
      if (count >= 200) {
        indexed.delete(path)
        return reply(400, { error: { message: 'second window rejected' } })
      }
      indexed.set(path, count + items.length)
    }
    return reply(200, {object:'list', data:items.map((s,index)=>({index,object:'embedding',embedding:vector(width,s)}))})
  }
  if (path.endsWith('/multimodal-embedding')) return reply(200, {output:{embeddings:[{index:0,embedding:vector(1024,'test')}]}})
  if (path.endsWith('/rerank')) return reply(200, {results:body.documents.map((_,index)=>({index,relevance_score:1/(index+1)}))})
  reply(404, {})
}).listen(Number(process.env.E2E_MOCK_PORT || 8080), process.env.E2E_MOCK_PORT ? '127.0.0.1' : undefined)
