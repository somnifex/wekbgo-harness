# WeKBGo-Harness 0.2.0 验证记录

[安装说明](../../README.md#快速开始) · [使用指南](../../plugins/wekbgo-harness/README.md) · [发布指南](release.md) · [0.1.0 验证与基准](verification-0.1.0.md)

## 交付范围

目标平台为 Windows x64，使用 DeepSeek Harness 0.4.0-rc.1 桌面版及其 Web 模板。[v0.2.0 发行页](https://github.com/somnifex/wekbgo-harness/releases/tag/v0.2.0) 提供以下主包和对应的 `SHA256SUMS`。

| 附件 | 字节 | SHA-256 |
| --- | ---: | --- |
| `wekbgo-harness-0.2.0.tgz` | 39577764 | `181306cf4a4ffd04ff90f41470bcca7a218a93ad8ab7130d35928e039bcfec92` |

主包包含原生程序、宿主插件、两份技能、量化中文 BGE 模型与许可。可选组件包仅在本地核验，未随本版分发。可按[组件说明](../../plugins/wekbgo-harness/components/README.md#生成离线包)自行生成，重新分发前请完成[组件许可检查](release.md#许可与校验)。

## 验证结果

| 检查 | 结果 |
| --- | --- |
| 构建与静态检查 | `npm pack` 成功，主包 25 个文件逐一与构建目录比对一致。组件包 34 个 wheel 的 SHA-256 与锁定清单匹配，另 6 个文件与安装脚本、清单和说明一致。 |
| 自动化测试 | Node.js 33 项通过。插件、原生入口和共享解析器通过 Go 短测或编译，`go vet` 通过。 |
| 安装与回退 | 在临时 DSH 档案检查离线安装、工具和技能注册、审批、配置重载失败回滚、重启、停用及卸载后保留原文。 |
| 多库管理 | Chrome 下检查侧栏入口、旧库兼容、拒绝嵌套目录、编辑、收藏、置顶、切换、移除保留原件、导入、检索、重建、整理和双窗口配置冲突。检查明暗主题和 375、820、1280 像素布局。 |
| 对话与工具 | 验证默认零选、单选、多选、清空、会话隔离、拒绝向不存在的会话授权、忙时拒绝改选、拒绝跨库广播写入、不同库同名文件回读和并发查询。首条消息经宿主调度 `kb_list`，返回的库编号与选择一致。 |

**验证边界**：首条消息使用本地受控模型适配器，目录选择和审批由测试模拟。未用本版本重新验证在线模型效果、离线组件安装、历史性能数据或独立服务端。旧版数据见 [0.1.0 验证记录](verification-0.1.0.md)和[原始查询耗时](benchmark.csv)。

## 复现

按[贡献指南](../../CONTRIBUTING.md#插件开发)运行基础检查，再按[发布指南](release.md#构建与验证)验证归档。以下为按需执行的专项回归，并非本版本全部执行的测试。

### 可选测试环境

在仓库根目录运行。真实报告用例 TestReportTables 从环境变量 WEKBGO_CSB051 读取指定 PDF，按 SHA-256 前缀校验版本，未提供时跳过。原件及页图均未随包分发。用已安装 Pillow 和 PyMuPDF 的 Python 运行 `plugins/wekbgo-harness/test/vision-fixtures.py <空目录>`，将 WEKBGO_VISION_FIXTURES 设为该目录绝对路径，WEKBGO_TEST_LAYOUT 设为检测器文件绝对路径。在具备 RapidOCR 的环境设置 `WEKBGO_TEST_OCR=1` 可在 DSH 安装测试中追加中文扫描件。Go 的 TestLocalLayoutDetector 与 DSH 的 install-smoke.mjs 分别验证 CPU 版面和子智能体。将 WEKBGO_PYTHON 设为带上述依赖的解释器绝对路径。仅显式设置 `WEKBGO_VISION_LIVE=live`、`wide`、`pages` 或 `charts` 时调用本机 127.0.0.1 的 48765 端口上的视觉服务，分别运行全部、宽表、页面或图表样张。只使用合成样张。

设置 `WEKBGO_TEST_OFFICE=1` 后，TestOfficeConversion 使用本机 LibreOffice 和带 python-docx、openpyxl、python-pptx 的 Python 生成旧版文档并检查回读。内存紧张时建议按包串行运行。

TestWPSImport 使用 [EVA 的固定版本测试资料](https://github.com/ylsdamxssjxxdd/eva/tree/f7a8c098c1e21144a84716738f8c59b1fabf0130/thirdparty/doc2md/tests)。将 WEKBGO_WPS_FIXTURES 设为包含 `测试.wps`、`测试.et` 和 `测试.dps` 的目录。测试先核对三个原件的 SHA-256，再调用本地解析器。样本不随插件分发。

TestFinancialStatements 通过 WEKBGO_BERKSHIRE_2024 指向[伯克希尔 2024 年报](https://www.berkshirehathaway.com/2024ar/2024ar.pdf)，提取固定的五页并在本地执行断言。TestMinerUKitOffline 需设置 WEKBGO_TEST_MINERU=1、WEKBGO_PYTHON 和 MinerU Kit 的 PATH。独立模型目录由 MINERU_MODEL_BASE_DIR 指定。设置 WEKBGO_TEST_LAYOUT_URL 可让 Web 测试向本机独立布局服务发出合成样张请求。WEKBGO_TEST_MINERU_PDF 指向该测试的两页合成样张时启用本地组件导入与回读。

构建依赖和 Windows 宿主安装步骤见插件说明。质量测试默认使用离线词形模型。显式设置 WEKBGO_QUALITY_MODEL=1 时使用已配置的模型，仅应在授权的测试环境运行。

### 专项命令

~~~powershell
go test -p 3 -tags sqlite_fts5 -short -timeout 6m ./...
go vet -tags sqlite_fts5,wekbgo_harness ./internal/harness/... ./cmd/wekbgo-harness ./internal/infrastructure/docparser
go test -tags sqlite_fts5 -count=1 -v -run '^(TestTableQuality|TestReportTables)$' ./internal/harness
go test -tags sqlite_fts5 -count=1 -v -run '^TestHybridQuality$' ./internal/harness/search
go test -tags sqlite_fts5 -run '^$' -bench '^BenchmarkHybrid$' -benchtime=100x -count=2 -cpu=1 ./internal/harness/search
go test -p 1 -count=1 -tags sqlite_fts5 -run 'MinerU' ./internal/infrastructure/docparser
$env:WEKBGO_TEST_COLD_INDEX='1'
go test -p 1 -count=1 -v -tags sqlite_fts5 -run 'TestColdIndexOpen|TestFullPreservesTwoGenerations|TestRebuildOutOfSpace|TestPublishAndRollback' ./internal/harness/search
Remove-Item Env:WEKBGO_TEST_COLD_INDEX
node --test plugins/wekbgo-harness/test/*.test.js
go test -race -p 2 -count=3 -tags sqlite_fts5 -run 'Test(HTTPReaderClosesIdleConnection|DocReaderHTTPReconnect|DocReaderGRPCReconnect|LateGRPCConnectionRetired|ReaderReuse|Session|UploadLifetime|WriterCancellationAndPool|MinerUConnectionReuse|Cancellation|SelectedUpload|InterruptedParse)' ./internal/harness/... ./internal/infrastructure/docparser
$env:WEKBGO_TEST_RESOURCES='1'
go test -p 1 -tags sqlite_fts5 -count=1 -v -cpu 2 -run '^TestVaultResourceLifetime$' ./internal/harness
Remove-Item Env:WEKBGO_TEST_RESOURCES
~~~
