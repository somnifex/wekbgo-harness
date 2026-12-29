# WeKBGo-Harness 0.7.0 候选验证记录

[当前验证记录](README.md) · [0.5.0 正式版](verification-0.5.0.md)

候选版目标平台为 Windows x64，宿主 DeepSeek Harness 0.4.0-rc.1。Node 67 项、Go 全量测试和 go vet 通过。针对新建的 0.7.0 归档，已在本机隔离 DSH 中运行完整安装回归，覆盖安装、重启、失败回滚、禁用、卸载后保留原件、从 0.5.0 升级和独立恢复。--web 流程覆盖含文字页、扫描页、混合页、空白页、图表和表格，智能解析、授权确认、拒绝、撤销、复核、页图和本机模拟 MinerU 均通过。Web 会话隔离、跨库后台解析、凭据回显、批量导入、分页、拖拽、窄屏和检索流程通过。0.7.0 离线 HTML 在 375、820 和 1366 像素宽度下通过检查，目录 19 项、内嵌图片 33 张。PDF 共 20 页，已检查文本、截图数量和页脚，并抽查整体缩略图。

以下在线 Qwen、离线 OCR 和 Browser-only 专项结果来自已验证的 0.6.0 最终候选包，不能视为 0.7.0 的新在线服务实测。使用归档 SHA-256 为 10b4add6a193533555c5c39485e979eab86cd59e977230cc0f6234239addf9b5 的 0.6.0 包完成 Qwen 在线实测。Qwen4-35B-A3B 对合成 PDF 第 2、4 页返回 HTTP 200，嵌入维度为 4096，混合检索结果包含 rerank 通道。启用离线 OCR 的 DSH 回归确认扫描页可读回文字且未调用视觉模型。Browser-only 专项通过页图许可、复核、能力检测、撤权和返回原页。0.7.0 重新打包沿用了已核验的原生程序和模型资产，包内摘要与 SHA256SUMS 已重新核对。第三方 DSH 视觉适配器的整件 PDF 解析能力仍未覆盖。

| 候选附件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| wekbgo-harness-0.7.0.tgz | 51514703 | 3284d40258efead30b93f7935ee63385e658bb1b916ad551a1487cb121cf22fe |
| wekbgo-harness-user-guide-0.7.0.html | 1765842 | c7914429a821b3fe9edddceecfd72799081bf14ca15485ecd1a71e9fe6f3bebc |
| wekbgo-harness-user-guide-0.7.0.pdf | 1559802 | f35b849d7be461a79f0707de8e9baeae1f5bd52f6f769fd016ac7f6e07d50614 |
