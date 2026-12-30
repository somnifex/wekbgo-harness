import { setTimeout as delay } from 'node:timers/promises'

export const requestDefaults = {
  visionConnection: 'host', visionUrl: '', visionCredential: '', visionThinking: 'off',
  visionThinkingFormat: 'enable_thinking', visionThinkingParams: '{}',
  visionMaxTokens: 8192, visionConcurrency: 8, visionRetries: 2, visionTimeout: 180,
}
const transient = new Set(['TIMEOUT', 'TRANSPORT', 'STREAM_CLOSED', 'SERVER', 'RATE_LIMIT', 'EMPTY_RESPONSE'])
const failure = (message, code) => Object.assign(new Error(message), { code })

export function thinkingParameters(config) {
  if (config.visionThinking === 'follow') return {}
  const low = config.visionThinking === 'low'
  if (low && !['reasoning_effort', 'custom'].includes(config.visionThinkingFormat)) throw failure('所选参数格式仅支持关闭思考，请选择推理强度或自定义参数', 'PARAMETER')
  switch (config.visionThinkingFormat) {
    case 'enable_thinking': return { enable_thinking: low }
    case 'chat_template_kwargs': return { chat_template_kwargs: { enable_thinking: low } }
    case 'thinking': return { thinking: { type: low ? 'enabled' : 'disabled' } }
    case 'reasoning_effort': return { reasoning_effort: low ? 'low' : 'none' }
    case 'custom': {
      const text = config.visionThinkingParams || '{}'
      if (text.length > 4096) throw failure('思考参数过长', 'PARAMETER')
      let value
      try { value = JSON.parse(text) } catch { throw failure('思考参数须为 JSON 对象', 'PARAMETER') }
      const allowed = ['enable_thinking', 'chat_template_kwargs', 'thinking', 'reasoning_effort', 'reasoning']
      if (!value || Array.isArray(value) || typeof value !== 'object' || Object.keys(value).some(k => !allowed.includes(k))) throw failure('思考参数仅支持思考控制字段', 'PARAMETER')
      const valid = (key, item) => {
        if (key === 'enable_thinking') return typeof item === 'boolean'
        if (key === 'reasoning_effort') return ['none', 'off', 'minimal', 'low'].includes(item)
        const fields = key === 'chat_template_kwargs' ? { enable_thinking: v => typeof v === 'boolean' }
          : key === 'thinking' ? { type: v => ['disabled', 'enabled'].includes(v), budget_tokens: v => Number.isSafeInteger(v) && v >= 0 && v <= 32768 }
          : { effort: v => ['none', 'off', 'minimal', 'low'].includes(v) }
        return item && !Array.isArray(item) && typeof item === 'object' && Object.keys(item).length > 0 && Object.entries(item).every(([k, v]) => Object.hasOwn(fields, k) && fields[k](v))
      }
      if (!Object.entries(value).every(([key, item]) => valid(key, item))) throw failure('思考参数的值或嵌套字段无效', 'PARAMETER')
      if (!Object.keys(value).length) throw failure('请填写思考控制参数', 'PARAMETER')
      if (!low && (value.enable_thinking === true || value.chat_template_kwargs?.enable_thinking === true || value.thinking?.type === 'enabled' || ['low','minimal'].includes(value.reasoning_effort) || ['low','minimal'].includes(value.reasoning?.effort))) throw failure('关闭思考时不能启用思考', 'PARAMETER')
      if (value.thinking?.type === 'enabled' && !Number.isSafeInteger(value.thinking.budget_tokens)) throw failure('启用低思考须设置思考词元上限', 'PARAMETER')
      return value
    }
    default: return {}
  }
}

export function selectEffort(info, mode = 'off') {
  if (mode === 'follow') return
  const ids = info?.reasoning?.efforts?.map(v => v.id) || []
  const preference = mode === 'low' ? ['low', 'minimal', 'none', 'off'] : ['off', 'none', 'minimal', 'low']
  return preference.find(id => ids.includes(id))
}

export function validateRequestSettings(config) {
  for (const [key, min, max, label] of [
    ['visionMaxTokens', 256, 32768, '单次最大输出'], ['visionConcurrency', 1, 8, '最大并发请求数'],
    ['visionRetries', 0, 5, '自动重试次数'], ['visionTimeout', 30, 600, '请求超时'],
  ]) if (!Number.isSafeInteger(config[key]) || config[key] < min || config[key] > max) throw failure(label + '须为 ' + min + ' 至 ' + max, 'PARAMETER')
  if (config.visionConnection === 'compatible') thinkingParameters(config)
  if (config.visionConnection === 'compatible') {
    let url
    try { url = new URL(config.visionUrl) } catch { throw failure('视觉服务地址无效', 'PARAMETER') }
    if (!['https:', 'http:'].includes(url.protocol) || url.username || url.password || url.search || url.hash) throw failure('视觉服务地址无效', 'PARAMETER')
    if (!config.visionModel?.trim()) throw failure('请填写视觉模型名称', 'PARAMETER')
  }
}

// 每个解析任务共用一个调度器。等待与退避不占用在途位置。
export function createVisionRuntime(config, progress = () => {}) {
  const cfg = { ...requestDefaults, ...config }
  if (!Number.isSafeInteger(cfg.visionConcurrency) || cfg.visionConcurrency < 1 || cfg.visionConcurrency > 8) throw failure('最大并发请求数须为 1 至 8', 'PARAMETER')
  let active = 0, peak = 0, retries = 0
  const queue = []
  const snapshot = () => ({ active, peak, waiting: queue.length, retries, limit: cfg.visionConcurrency })
  const report = () => progress({ requests: snapshot() })
  function acquire(signal) {
    signal.throwIfAborted()
    return new Promise((resolve, reject) => {
      const entry = { resolve, reject, signal }
      entry.abort = () => {
        const index = queue.indexOf(entry)
        if (index >= 0) queue.splice(index, 1)
        reject(signal.reason)
        report()
      }
      signal.addEventListener('abort', entry.abort, { once: true })
      queue.push(entry)
      drain()
    })
  }
  function drain() {
    while (active < cfg.visionConcurrency && queue.length) {
      const entry = queue.shift()
      entry.signal.removeEventListener('abort', entry.abort)
      if (entry.signal.aborted) { entry.reject(entry.signal.reason); continue }
      active++
      peak = Math.max(peak, active)
      entry.resolve(() => { active--; drain() })
    }
    report()
  }
  function countRetry() { retries++; report() }
  return { config: cfg, snapshot, countRetry, async run(signal, action, retry = {remaining:cfg.visionRetries}) {
    for (let attempt = 0; ; attempt++) {
      const release = await acquire(signal)
      const controller = new AbortController()
      const combined = AbortSignal.any([signal, controller.signal])
      const timer = setTimeout(() => controller.abort(failure('视觉模型请求超时', 'TIMEOUT')), cfg.visionTimeout * 1000)
      let error
      try { return await action(combined, attempt) }
      catch (err) { signal.throwIfAborted(); error = controller.signal.aborted ? controller.signal.reason : err }
      finally { clearTimeout(timer); release() }
      if (!transient.has(error?.code) || retry.remaining <= 0) throw error
      retry.remaining--
      countRetry()
      await delay(Math.min(30000, Math.max(error.retryAfter || 0, 750 * 2 ** attempt)), undefined, { signal })
    }
  } }
}

async function compatibleCall(host, config, request) {
  const { signal } = request
  const messages = []
  for (const message of request.messages) {
    const content = []
    for (const block of message.content) {
      if (block.type === 'text') content.push(block)
      else if (block.type === 'image') {
        const saved = await host.attachments.readImage(block.attachment, signal)
        const bytes = Buffer.from(saved.data)
        const type = bytes.subarray(0, 8).equals(Buffer.from('89504e470d0a1a0a', 'hex')) ? 'image/png' : bytes.subarray(0, 3).toString('hex') === 'ffd8ff' ? 'image/jpeg' : ''
        if (!type || bytes.length > 16 * 1024 * 1024) throw failure('页面图像无效', 'PARAMETER')
        content.push({ type: 'image_url', image_url: { url: 'data:' + type + ';base64,' + bytes.toString('base64') } })
      } else throw failure('视觉请求内容无效', 'PARAMETER')
    }
    messages.push({ role: message.role, content })
  }
  const credential = config.visionCredential && await host.credentials?.resolve(config.visionCredential)
  if (config.visionCredential && !credential?.value) throw failure('找不到所选凭据', 'AUTHENTICATION')
  let response
  try {
    response = await fetch(config.visionUrl.replace(/\/$/, '') + '/chat/completions', {
      method: 'POST', redirect: 'error', signal,
      headers: { 'Content-Type': 'application/json', ...(credential?.value && { Authorization: 'Bearer ' + credential.value }) },
      body: JSON.stringify({ model: config.visionModel, messages, max_tokens: request.maxTokens, temperature: 0, stream: false, ...thinkingParameters(config) }),
    })
  } catch (error) { signal.throwIfAborted(); throw failure('视觉模型连接失败', 'TRANSPORT') }
  if (!response.ok) {
    await response.body?.cancel()
    const code = response.status === 429 ? 'RATE_LIMIT' : response.status >= 500 ? 'SERVER' : response.status === 401 || response.status === 403 ? 'AUTHENTICATION' : 'PARAMETER'
    const error = failure('视觉模型请求失败（HTTP ' + response.status + '）', code)
    const after = response.headers.get('retry-after')
    error.retryAfter = Math.min(30000, Math.max(0, Number(after) * 1000 || Date.parse(after) - Date.now() || 0))
    throw error
  }
  const reader = response.body.getReader()
  const chunks = []
  let length = 0
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      length += value.length
      if (length > 2 * 1024 * 1024) throw failure('视觉模型响应过大', 'LIMIT')
      chunks.push(value)
    }
  } catch (error) {
    signal.throwIfAborted()
    if (error.code) throw error
    throw failure('视觉模型响应中断', 'STREAM_CLOSED')
  } finally { await reader.cancel().catch(() => {}); reader.releaseLock() }
  let result
  try { result = JSON.parse(Buffer.concat(chunks).toString('utf8')) } catch { throw failure('视觉模型响应格式错误', 'PARAMETER') }
  const choice = result.choices?.[0]
  if (choice?.finish_reason === 'length') throw failure('视觉模型输出不完整', 'OUTPUT_LIMIT')
  if (choice?.finish_reason === 'content_filter') throw failure('视觉模型拒绝处理此图像', 'CONTENT_FILTER')
  if (choice?.finish_reason !== 'stop') throw failure('视觉模型结束状态无效', 'RESPONSE_FORMAT')
  const text = choice.message?.content
  if (typeof text !== 'string' || !text.trim()) throw failure('视觉模型返回空内容', 'EMPTY_RESPONSE')
  if (result.usage?.completion_tokens > request.maxTokens) throw failure('视觉模型超过单次输出上限', 'OUTPUT_LIMIT')
  return { raw: stripThinking(text), usage: result.usage }
}

export async function executeVision(host, request, progress, consume) {
  const runtime = host.visionRuntime || createVisionRuntime({}, progress)
  const config = runtime.config
  const {retry, ...payload} = request
  return runtime.run(request.signal, async (signal, attempt) => {
    const maxTokens = Math.min(request.maxTokens || config.visionMaxTokens, config.visionMaxTokens)
    if (attempt) progress?.({ calls: 1 })
    if (config.visionConnection === 'compatible') {
      progress?.({ thinking: config.visionThinking })
      const result = await compatibleCall(host, config, { ...payload, signal, maxTokens })
      if (result.usage) progress?.({ usage: { inputTokens: result.usage.prompt_tokens, outputTokens: result.usage.completion_tokens }, tokens: result.usage.completion_tokens || 0 })
      return { raw: result.raw }
    }
    const base = { provider: request.provider, model: request.model, maxTokens }
    const prepared = host.llm.prepareCall && await host.llm.prepareCall(base, signal, (controls, info) => {
      const effort = selectEffort(info, config.visionThinking)
      return { ...controls, ...(effort !== undefined && { reasoningEffort: effort }) }
    })
    progress?.({ thinking: prepared?.config.reasoningEffort || (config.visionThinking === 'follow' ? 'follow' : 'unsupported') })
    const options = { ...payload, ...(prepared?.config || base), signal, tools: [] }
    return consume(prepared ? prepared.stream(options) : host.llm.stream(options), options)
  }, retry)
}

export function stripThinking(text) {
  return text.replace(/^\s*<think>[\s\S]*?<\/think>\s*/i, '')
}
