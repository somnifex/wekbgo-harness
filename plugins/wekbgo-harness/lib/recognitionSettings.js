// 同一组一起保存或恢复，避免自动模式沿用全局固定模型的提供方。
export const recognitionGroups = {
  parser: ['parser'],
  vision: ['visionSelection', 'visionProvider', 'visionModel'],
  offlineOcr: ['offlineOcr'],
  quality: ['recognitionQuality', 'visionEdge', 'parseBudget', 'outputBudget', 'recognitionScope'],
  reviewPreset: ['reviewPreset'],
  keepTables: ['keepTables'],
  keepImages: ['keepImages'],
}
export const recognitionFields = Object.values(recognitionGroups).flat()

export function hasOverride(values, group) {
  return recognitionGroups[group].some(key => values?.[key] !== undefined)
}

export function updateOverrides(saved, changes, reset, current) {
  const next = { ...saved }
  for (const [group, keys] of Object.entries(recognitionGroups)) {
    if (reset.includes(group)) for (const key of keys) delete next[key]
    if (hasOverride(changes, group)) {
      for (const key of keys) if (current[key] !== undefined) next[key] = current[key]
    }
  }
  return next
}

export function mergeRecognition(global, row = {}) {
  const cfg = { ...global }
  if (row.smartDefault && cfg.parser === 'auto') cfg.parser = 'smart'
  for (const key of recognitionFields) {
    const value = row.recognition?.[key]
    if (typeof value === typeof cfg[key]) cfg[key] = value
  }
  // 全局允许整件发送时，本库改写接收方或页图范围仍需限制为页图。
  const localDelivery = ['parser', 'vision', 'quality'].some(group => hasOverride(row.recognition, group))
  if (localDelivery && cfg.parser !== 'mineru') {
    cfg.splitDelivery = true
    cfg.allowWholeDocument = false
  }
  if (cfg.parser === 'smart' || cfg.parser === 'vlm' && cfg.splitDelivery) cfg.parseAll = cfg.recognitionScope === 'all'
  if (cfg.parser === 'mineru' && ['self','cloud'].includes(cfg.mineruMode) && cfg.splitDelivery) cfg.parseAll = cfg.allowWholeDocument
  return cfg
}

export function grantChanged(before, after) {
  return ['parser', ...recognitionGroups.vision, 'recognitionScope'].some(k => before[k] !== after[k])
}

export function modelName(cfg) {
  if (cfg.visionProvider) return cfg.visionProvider + ' · ' + cfg.visionModel
  return cfg.visionSelection === 'current' ? '仅跟随对话模型' : cfg.visionSelection === 'fixed' ? '未选择模型' : '自动选择'
}
