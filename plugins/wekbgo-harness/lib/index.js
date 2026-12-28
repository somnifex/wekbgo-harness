import { managementRoute } from './management.js'
import Schema from '@deepseek-ai/schemastery'
import { defineTool } from '@deepseek-ai/dsh-tools'
import { configSchema, defaults, environment, routeNames } from './config.js'
import { check, permit, previewChange, specs } from './tools.js'
import { startWorker } from './worker.js'
import { preparePdf, restrictReview } from './vision.js'
import { createJobs, estimate, usesVision } from './jobs.js'
import { registerSkills } from './skills.js'

export const name = 'wekbgo-harness'
export const inject = ['tools']
export const Config = configSchema(Schema)

function runtime(ctx, config) {
  const host = {
    get profile() { return ctx.get('profileContext') },
    get approval() { return ctx.get('approval') },
    get credentials() { return ctx.get('credentials') },
    get attachments() { return ctx.get('attachments') },
    get llm() { return ctx.get('llm') },
    get agentPresets() { return ctx.get('agentPresets') },
    restrictReview: id => restrictReview(ctx, id),
    get subagents() { return ctx.get('subagents') },
  }
  let starting, disposed = false
  async function getWorker() {
    if (disposed) throw new Error('插件已停用')
    const pending = starting ??= environment(host, config).then(startWorker)
    let worker
    try { worker = await pending } catch (err) {
      if (starting === pending) starting = undefined
      throw err
    }
    if (disposed) { worker.dispose(); throw new Error('插件已停用') }
    if (!worker.closed) return worker
    if (starting === pending) starting = undefined
    return getWorker()
  }
  const jobs = createJobs(config, getWorker, host)
  const route = managementRoute(config, getWorker, jobs, host)
  return { config, host, getWorker, jobs, route, async close() {
    const closing = jobs.close()
    disposed = true
    const worker = await starting?.catch(() => undefined)
    await Promise.all([worker?.dispose(), closing])
  } }
}

export function apply(ctx, settings) {
  const readConfig = () => Object.fromEntries(Object.entries(defaults).map(([name, fallback]) => [name, settings[name]?.get?.() ?? settings[name] ?? fallback]))
  let active = runtime(ctx, readConfig())
  // DSH 原地更新动态配置。每次换库或改模型都撤销旧进程与尚未使用的授权。
  function refresh(force = false) {
    const config = readConfig()
    if (!force && Object.keys(config).every(key => config[key] === active.config[key])) return
    const old = active
    active = runtime(ctx, config)
    return old.close()
  }
  ctx.on('loader/volatile-update', () => refresh())
  ctx.on('credentials/reference-updated', ref => {
    if (ref && Object.entries(active.config).some(([k,v]) => k.endsWith('Credential') && v === ref)) return refresh(true)
  })
  ctx.effect(() => () => active.close())
  ctx.inject(['skills'], registerSkills)
  ctx.inject(['connection'], sub => sub.connection?.fetch.register({
    ...active.route,
    async fetch(request) {
      const source = active
      const response = await source.route.fetch(request)
      return source === active || response.headers.has('X-WeKBGo-Credential-Saved') ? response : Response.json({ error: '设置已更改，请重新打开' })
    },
  }))
  for (const [method, [description, parameters]] of Object.entries(specs)) {
    ctx.tools.register(defineTool({
      name: method, description, parameters, timeoutMs: 900000,
      output: { schema: { type: 'string' }, render: (_args, text) => [{ type: 'text', text }] },
      async execute(args, exec) {
        exec.signal.throwIfAborted()
        const source = active
        const { config, getWorker, jobs, host } = source
        args = structuredClone(args)
        check(method, args)
        const run = async (op, params) => (await getWorker()).request(op, params, exec.signal)
        if (method === 'kb_inspect' && args.jobId) return JSON.stringify(await jobs.status(args.jobId) || { state: '未找到任务' })
        const tracked = method === 'kb_import' || method === 'kb_reindex'
        let channels = routeNames(config, method, args)
        const targets = []
        let estimateResult, selected
        if (tracked) {
          estimateResult = await estimate(config, method, args, run)
          targets.push(...estimateResult.lines)
          if (method === 'kb_import') {
            args.revision = estimateResult.info.revision
            if (usesVision(config, args.path)) {
              const route = exec.agent.model?.current()
              selected = { provider: config.visionProvider || route?.provider, model: config.visionModel || route?.model }
              const info = selected.provider && selected.model && await host.llm?.resolveModelInfo(selected.provider, selected.model, exec.signal)
              const pdf = await preparePdf(host.llm, config, args, estimateResult.info, selected, info, exec.signal)
              if (pdf) {
                selected.pdf = pdf
                targets.splice(2, targets.length - 2, '调用 1 次', '最多输出 ' + pdf.config.maxTokens + ' 词元')
                channels = routeNames({ ...config, parser: 'local' }, method, args)
                channels.push('发送完整 PDF 原件 · ' + selected.provider + ' · ' + selected.model)
              } else if (!info?.inputModalities?.includes('image')) {
                if (config.parser !== 'vlm' || config.visionProvider) throw new Error('请选择支持图片的模型')
                selected.localOnly = true
                targets.splice(2)
                channels = routeNames({ ...config, parser: 'local' }, method, args)
                targets.push('当前模型不支持图片，使用本地解析')
              } else targets.push(selected.provider + ' · ' + selected.model)
            }
          }
        }
        if (method === 'kb_update' && args.mode !== 'move') targets.push(await previewChange(run, args))
        if (channels.length || targets.length || method === 'kb_save' || method === 'kb_update' || method === 'kb_reindex') targets.unshift('知识库 · ' + config.root)
        await permit(host, exec, method, args, targets, channels)
        if (source !== active) throw new Error('设置已更改，请重新确认')
        if (tracked || method === 'kb_update' && args.mode !== 'move') {
          const task = jobs.start(method, args, estimateResult?.info ?? { documents: 1 }, { agent: exec.agent, signal: exec.signal, selected })
          return JSON.stringify(await task)
        }
        const request = method === 'kb_search' && !config.queryExpansion ? { ...args, extensions: [] } : args
        return JSON.stringify(await run(method, request))
      },
    }))
  }
}
