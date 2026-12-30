import { resolveVisionRoute } from './recognition.js'

export const isRecognition = config => ['smart','vlm'].includes(config.parser)
export const visualFile = /[.](pdf|png|jpe?g|bmp|tiff?|webp|gif)$/i

export const withFigures = (config, path) => config.parser === 'smart' && config.imageUnderstanding && /[.](pdf|png|jpe?g|webp|gif|tiff?|bmp|docx?|pptx?|xlsx?|et|ods|wps|dps|epub|xmind|md|markdown|html?|mhtml?)$/i.test(path)

export async function createParsePlan(host, config, args, info, run, signal, agent) {
  if (!isRecognition(config) || !visualFile.test(args.path) && !withFigures(config,args.path)) return
  if (!info.revision || args.revision && args.revision !== info.revision) throw new Error('文档版本已变化')
  const pages = info.pageNumbers
  if (!Number.isSafeInteger(info.pages) || info.pages < 1 || info.pages > 2000 || !Array.isArray(pages) || pages.length !== info.selected || pages.some((p,i) => !Number.isSafeInteger(p) || p < 1 || p > info.pages || p <= pages[i-1] || args.page && args.page !== p)) throw new Error('无法确认识别范围')
  if (args.page && !pages.length) throw new Error('当前页不需要识别')
  const images = withFigures(config,args.path) && !args.page && !args.transcript
  const local = (nativeOnly, reason) => ({ localOnly: true, nativeOnly, reason, ...(images && { images:true }) })
  if (args.transcript && !pages.length) throw new Error('全文转录没有可发送的非空白页')
  if (!pages.length && !(images && info.figures)) return local(true, '直接读取文字，无需发送页图')
  if (!args.page && !args.supplement && config.offlineOcr === 'prefer' && (await run('kb_components', {})).ocr) return local(false, '使用离线文字识别')
  const route = await resolveVisionRoute(host, config, agent, signal)
  if (!route) {
    if (args.transcript || args.page || args.figure || config.visionProvider) throw new Error('请选择支持图片的模型')
    return local(config.offlineOcr === 'off', config.offlineOcr === 'off' ? '未找到视觉模型，保留未识别页' : '未找到视觉模型，尝试离线文字识别')
  }
  const selected = { ...route, ...(images && { images:true }), nativeOnly: true, pages, path: args.path, revision: info.revision, page: args.page, refresh: args.refresh }
  if (args.transcript) {
    selected.transcript = true
  }
  const target = route.provider + ' · ' + route.model
  selected.summary = [target]
  if (pages.length) selected.summary.push(args.transcript && !args.page ? '逐页发送全部 ' + pages.length + ' 张非空白页图' : '发送第 ' + pages.join('、') + ' 页的图片')
  if (args.figure) selected.summary.push('仅发送所选图片和相关文字')
  else if (images) selected.summary.push('发送文档插图和相关文字，已发现 ' + (info.figures || 0) + ' 张候选图，识别时可能发现更多。仅发送图片及相关文字，按实际调用计费。')
  if (config.reviewPreset) selected.summary.push('另用原图和转录复核 · ' + config.reviewPreset)
  return selected
}
