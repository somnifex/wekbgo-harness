# WeKBGo-Harness 0.2.2 验证记录

[安装说明](../../README.md#快速开始) · [使用指南](../../plugins/wekbgo-harness/README.md) · [发布指南](release.md) · [0.2.0 验证](verification-0.2.0.md) · [0.1.0 验证与基准](verification-0.1.0.md)

## 交付范围

目标平台为 Windows x64，兼容 DeepSeek Harness 0.4.0-rc.1。主包包含宿主插件、原生程序、两份技能、量化中文 BGE 模型及许可。可选 Python 组件按[组件说明](../../plugins/wekbgo-harness/components/README.md)单独安装或构建。

本记录对应 0.2.2 本地候选版，主包与 `SHA256SUMS` 保存在 `dist/wekbgo-harness/0.2.2/`。最新结果见[当前版本验证](README.md)。

| 附件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `wekbgo-harness-0.2.2.tgz` | 39579980 | `39d8086ba086403dae4dc420619bd51ab1cfbb571c87c0f183c9399017ae9e4b` |

## 验证结果

| 检查 | 结果 |
| --- | --- |
| Go 短测 | 原生入口、知识库核心、解析、搜索、传输、存储及共享解析器通过 |
| Go 静态检查 | `go vet` 通过 |
| Node 测试 | 命令行 Node 与 DSH 内置 Node 均为 39 项全部通过 |
| Windows 归档 | 25 个文件与本地源码、模型及许可逐一比对一致；EXE 为 x64，嵌入 `asInvoker` 清单，程序摘要匹配 |
| 原生进程诊断 | 非目录路径和损坏索引分别返回分类退出码 11、12；重复启动、未完成上传清理和版本恢复通过 |
| DSH 安装及升级 | 隔离配置中安装及从 0.2.0 原地升级通过，保留原有配置、笔记、任务和检索；重载失败回滚、重启、禁用和卸载后保留原文通过 |
| Web 管理与会话 | 默认 `~/WeKnowledge`、多库切换、默认零选及单选/多选/清空、会话隔离、忙时拒绝改选、导入、检索、重建、整理、双窗口冲突及凭据轮换通过 |
| 设置与窄屏 | 版本显示、Windows 兼容模式默认关闭、地址示例随服务切换通过；375、820、1280 像素管理页及窄屏设置无横向溢出 |

原生程序 SHA-256：`c1c8a63926f7137f78308d939f7654649b69e0b479001cca19623a39a1d3e704`。

## 验证边界

Windows 兼容模式仅在显式开启时给原生子进程设置 `__COMPAT_LAYER=WIN8RTM`。环境传递已通过单测，但本次未在发生异常的终端防护环境复测。该开关可能缓解特定终端环境的启动问题，无法据此确认安全软件与 Go 运行时冲突的根因。

会话首条消息使用离线模型适配器，目录选择和审批决定由测试模拟。本次未重新验证在线模型效果、可选 Python 组件安装及性能。

历史版本的在线模型、解析效果和性能结果不能视为本版的重新验证。历史记录见 [0.2.0](verification-0.2.0.md)、[0.1.0](verification-0.1.0.md)及[基准数据](benchmark.csv)。

## 复现

基础检查和发布步骤见[贡献指南](../../CONTRIBUTING.md#插件开发)及[构建与验证](release.md#构建与验证)。在仓库根目录运行以下命令。

~~~powershell
go test -short -tags sqlite_fts5 ./cmd/wekbgo-harness ./internal/harness/... ./internal/infrastructure/docparser
go vet -tags sqlite_fts5,wekbgo_harness ./cmd/wekbgo-harness ./internal/harness/... ./internal/infrastructure/docparser
npm --prefix plugins/wekbgo-harness test
~~~

Windows 上在插件目录生成主包后运行隔离安装及浏览器回归。测试会创建专用临时配置，不修改个人 DSH 配置。

~~~powershell
Set-Location plugins/wekbgo-harness
npm pack
node test/install-smoke.mjs --web
~~~

旧包升级回归可通过 `WEKBGO_UPGRADE_FROM` 指定待验证的历史 `.tgz` 绝对路径。可选解析、OCR、布局及性能用例见[专项回归命令](verification-0.2.0.md#复现)。
