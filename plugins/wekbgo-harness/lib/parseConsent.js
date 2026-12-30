// 长期许可只允许在当前登记下向同一模型发送选中的页图。与任务断点分开存放。
export function grantKey(config, route) {
  if (!config.registration || !route?.provider || !route.model) return
  return JSON.stringify(['page-recognition-v1', config.registration, config.root, route.provider, route.model,
    config.visionConnection, config.visionUrl, config.visionCredential, config.parser, config.visionSelection, config.visionProvider, config.visionModel, config.recognitionScope, config.imageUnderstanding ? 'figures-context-v1' : 'pages'])
}

export function pageConsent(config, libraries, save) {
  const row = () => libraries().find(r => r.root === config.root && r.registration === config.registration)
  return {
    hasPageGrant(route) {
      const key = grantKey(config, route)
      return !!key && key === row()?.pageGrant
    },
    async rememberPages(route) {
      const key = grantKey(config, route)
      if (!key || !row()) throw new Error('请先保存知识库设置')
      await save(config.root, config.registration, key)
    },
  }
}
