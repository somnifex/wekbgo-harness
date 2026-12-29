import { recognitionFields, defaults } from './config.js'

export function effectiveConfig(global, row) {
  const cfg = { ...defaults, ...global, root: row.root, registration: row.registration }
  if (row.smartDefault && cfg.parser === 'auto') cfg.parser = 'smart'
  for (const key of recognitionFields) {
    const value = row.recognition?.[key]
    if (typeof value === typeof defaults[key]) cfg[key] = value
  }
  if (row.recognition?.parser && cfg.parser !== 'mineru') { cfg.splitDelivery = true; cfg.allowWholeDocument = false }
  if (cfg.parser === 'smart' || cfg.parser === 'vlm' && cfg.splitDelivery) cfg.parseAll = cfg.recognitionScope === 'all'
  if (cfg.parser === 'mineru' && ['self','cloud'].includes(cfg.mineruMode) && cfg.splitDelivery) cfg.parseAll = cfg.allowWholeDocument
  return cfg
}

export function executionChanged(old, next) {
  return old.registration !== next.registration || Object.keys(defaults).some(key => !['librariesInitialized','listPageSize'].includes(key) && old[key] !== next[key])
}

export async function visionModels(llm, signal) {
  const providers = await llm?.listProviders?.() || []
  const groups = await Promise.allSettled(providers.map(async provider => {
    const models = await llm.listModels(provider.id)
    signal?.throwIfAborted()
    return models.filter(m => m.inputModalities?.includes('image')).map(m => ({
      provider: provider.id, model: m.id, label: (provider.name || provider.id) + ' · ' + (m.name || m.id),
    }))
  }))
  return groups.flatMap(group => group.value || [])
}

// 选择接收方不会发送样张。显式指定失效时不擅自更换服务商。
export async function resolveVisionRoute(host, cfg, agent, signal) {
  const fixed = cfg.visionProvider || cfg.visionSelection === 'fixed'
  const current = agent?.model?.current()
  async function inspect(route) {
    if (!route?.provider || !route.model) return
    const { provider, model } = route
    const info = await host.llm?.resolveModelInfo(provider, model, signal)
    if (info?.inputModalities?.includes('image') && host.attachments) return { provider, model }
  }
  if (fixed) {
    const route = await inspect({ provider: cfg.visionProvider, model: cfg.visionModel }).catch(() => { signal?.throwIfAborted() })
    if (!route) throw new Error('请选择支持图片的模型，指定模型不可用')
    return route
  }
  const active = await inspect(current).catch(() => { signal?.throwIfAborted() })
  if (active || cfg.visionSelection === 'current') return active
  const models = await visionModels(host.llm, signal).catch(() => { signal?.throwIfAborted(); return [] })
  const preferred = models.find(m => host.hasPageGrant?.(m))
  for (const model of preferred ? [preferred, ...models.filter(m => m !== preferred)] : models) {
    try {
      const route = await inspect(model)
      if (route) return route
    } catch { signal?.throwIfAborted() }
  }
}
