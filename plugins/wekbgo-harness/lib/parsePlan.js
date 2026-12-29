import { resolveVisionRoute } from './recognition.js'

export const isRecognition = config => ['smart','vlm'].includes(config.parser)
export const visualFile = /[.](pdf|png|jpe?g|bmp|tiff?|webp|gif)$/i

export async function createParsePlan(host, config, args, info, run, signal, agent) {
  if (!isRecognition(config) || !visualFile.test(args.path)) return
  if (!info.revision || args.revision && args.revision !== info.revision) throw new Error('文档版本已变化')
  const pages = info.pageNumbers
  if (!Number.isSafeInteger(info.pages) || info.pages < 1 || info.pages > 2000 || !Array.isArray(pages) || pages.length !== info.selected || pages.some((p,i) => !Number.isSafeInteger(p) || p < 1 || p > info.pages || p <= pages[i-1] || args.page && args.page !== p)) throw new Error('无法确认识别范围')
  if (args.page && !pages.length) throw new Error('当前页不需要识别')
  const local = (nativeOnly, reason) => ({ localOnly: true, nativeOnly, reason })
  if (!pages.length) return local(true, '直接读取文字，无需发送页图')
  if (!args.page && config.offlineOcr === 'prefer' && (await run('kb_components', {})).ocr) return local(false, '使用离线文字识别')
  const route = await resolveVisionRoute(host, config, agent, signal)
  if (!route) {
    if (args.page || config.visionProvider) throw new Error('请选择支持图片的模型')
    return local(config.offlineOcr === 'off', config.offlineOcr === 'off' ? '未找到视觉模型，保留未识别页' : '未找到视觉模型，尝试离线文字识别')
  }
  const selected = { ...route, nativeOnly: true, pages, path: args.path, revision: info.revision, page: args.page, refresh: args.refresh }
  const target = route.provider + ' · ' + route.model
  selected.summary = [target, '发送第 ' + pages.join('、') + ' 页的图片', '每份最多调用 ' + config.parseBudget + ' 次，输出 ' + config.outputBudget + ' 词元']
  if (config.reviewPreset) selected.summary.push('另用原图和转录复核 · ' + config.reviewPreset)
  return selected
}
