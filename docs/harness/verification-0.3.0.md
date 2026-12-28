# WeKBGo-Harness 0.3.0 验证记录

[图文用户手册](user-guide.md) · [插件参考](../../plugins/wekbgo-harness/README.md) · [发布指南](release.md) · [上版验证](verification-0.2.2.md)

## 交付范围

目标平台为 Windows x64，兼容 DeepSeek Harness 0.4.0-rc.1。主包包含宿主插件、原生程序、两份技能、量化中文 BGE 模型及许可。可选 Python 组件按[组件说明](../../plugins/wekbgo-harness/components/README.md)单独安装或构建。

[0.3.0 发行附件](https://github.com/somnifex/wekbgo-harness/releases/tag/v0.3.0)在本地归档于 `dist/wekbgo-harness/0.3.0/`。`SHA256SUMS` 覆盖下列三个附件。批量导入前请查看[已知问题](#已知问题)，尤其是大笔记和同库任务冲突。

| 附件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `wekbgo-harness-0.3.0.tgz` | 39600797 | `c62dd95582cbea8e1fa96043e9adf2fc9152c1034fb2516b641549218a01eba7` |
| `wekbgo-harness-user-guide-0.3.0.html` | 1085403 | `98b1088d0fc12253d2814ffa86072e75a858a56eadc301dce951c147a55e035b` |
| `wekbgo-harness-user-guide-0.3.0.pdf` | 1125597 | `d8f417f9170eb0a23d43c948bb92936285892cdaeea575f5de5e400f62c9f952` |

## 验证结果

| 检查 | 结果 |
| --- | --- |
| Go 短测 | 原生入口、知识库核心、解析、搜索、传输、存储及共享解析器通过 |
| Go 静态检查 | `go vet` 通过 |
| Node 测试 | 命令行 Node 测试 52 项全部通过 |
| Windows 归档 | 27 个文件与本地源码、模型及许可逐一比对一致；EXE 为 x64，嵌入 `asInvoker` 清单，程序及模型摘要匹配 |
| DSH 安装及升级 | 图形界面以绝对路径安装并启用成功。隔离配置从 0.2.2 原地升级，保留原有配置、笔记、任务和检索；重载失败回滚、重启、禁用和卸载后保留原文通过 |
| 多库及导入 | 批量多选、文件夹递归、预检、跳过、拖拽、分页、重试通过。模拟慢速 HTTP 解析时，整批原件已保存，可同库浏览和跨库切换，结果写回原库。移除登记、永久删除、清空后重新登记通过 |
| Web 管理与会话 | 默认 `~/WeKnowledge`、多库切换、默认零选及单选/多选/清空、会话隔离、忙时拒绝改选、导入、检索、重建、整理、双窗口冲突及凭据轮换通过 |
| 设置与窄屏 | 版本显示、Windows 兼容模式默认关闭、地址示例随服务切换通过；375、820、1280 像素管理页及窄屏设置无横向溢出 |
| 手册 | HTML 离线加载 23 张截图，13 个目录项有效，360、390、768、1280 像素下无横向溢出。PDF 共 14 页，已渲染逐页检查 |

原生程序 SHA-256：`5a0d0b5d14e0a5863435b45c9c16974150d741e052bfb1c6bdf46dc5b98e9c44`。

## 已知问题

下列情形来自专项审查，未包含在上表的通过结论内。前三项使用临时库和原生进程复现，其余使用插件模拟环境复现。只在隔离环境中使用合成文件复查。

| 触发条件 | 影响和临时处理 |
| --- | --- |
| 上传 16 MiB + 1 字节的 `.md` | 上传上限与笔记读取上限不同，导致整个目录读取失败。上传前拆分；已有超限文件先备份再移出库。需对齐预检、写入和读取限制，并验证旧库仍可浏览。 |
| 同批含 `docs/sample.md` 和 `docs/sample.md/sub.md` | 文件和目录占用同一路径，预检可能同时通过。先改名；需覆盖跨页路径冲突。 |
| 同路径的空文件排在有效文件之前 | 两项都可能被跳过。先移除空文件，单独导入有效文件。 |
| 确认或启动批次后丢失响应 | 可能阻塞同库导入约 30 分钟，或显示失败但后台已完成。先核对任务及原件，避免直接重复提交。 |
| 网页上传时从对话重建同库索引 | 上传可能失败且重试仍提示占用。等待导入结束再重建；需验证网页和会话的任务互斥。 |
| 待复核 PDF 后紧跟成功的笔记 | 早期任务可按编号查询，原页入口可能只对应最后一个任务。先核对原件，再单独重试目标文件。 |
| 大批量上传时连续刷新进度 | 客户端多次复制完整清单，可能造成卡顿。建议拆成较小批次。 |

## 验证边界

Windows 兼容模式仅在显式开启时给原生子进程设置 `__COMPAT_LAYER=WIN8RTM`。环境传递已通过单测，但本次未在发生异常的终端防护环境复测。该开关可能缓解特定终端环境的启动问题，无法据此确认安全软件与 Go 运行时冲突的根因。

会话首条消息使用离线模型适配器，目录选择和审批决定由测试模拟。慢解析响应来自本机模拟服务。本次未重新验证实际 MinerU 部署、在线模型效果、可选 Python 组件安装及性能。

历史版本的在线模型、解析效果和性能结果不能视为本版的重新验证。历史记录见 [0.2.0](verification-0.2.0.md)、[0.1.0](verification-0.1.0.md)及[基准数据](benchmark.csv)。

## 复现

基础检查和发布步骤见[贡献指南](../../CONTRIBUTING.md#插件开发)及[构建与验证](release.md#构建与验证)。在仓库根目录运行以下命令。

~~~powershell
go test -short -tags sqlite_fts5 ./cmd/wekbgo-harness ./internal/harness/... ./internal/infrastructure/docparser
go vet -tags sqlite_fts5,wekbgo_harness ./cmd/wekbgo-harness ./internal/harness/... ./internal/infrastructure/docparser
npm --prefix plugins/wekbgo-harness test
node scripts/build-harness-guide.mjs
~~~

Windows 上在插件目录生成主包后运行隔离安装及浏览器回归。测试会创建专用临时配置，不修改个人 DSH 配置。

~~~powershell
Set-Location plugins/wekbgo-harness
npm pack
$env:WEKBGO_UPGRADE_FROM = (Resolve-Path '../../dist/wekbgo-harness/0.2.2/wekbgo-harness-0.2.2.tgz').Path
node test/install-smoke.mjs --web
~~~

旧包升级回归可通过 `WEKBGO_UPGRADE_FROM` 指定待验证的历史 `.tgz` 绝对路径。可选解析、OCR、布局及性能用例见[专项回归命令](verification-0.2.0.md#复现)。
