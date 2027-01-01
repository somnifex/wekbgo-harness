# WeKBGo-Harness

WeKBGo-Harness 是 [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) 的本地知识库插件。把笔记和文档放在自己的文件夹里，在对话中选择要查阅的知识库，检索资料并核对原文。无需部署数据库或 WeKBGo 服务端。

[图文用户手册](docs/harness/user-guide.md) · [快速开始](#快速开始) · [插件参考](plugins/wekbgo-harness/README.md) · [文档](docs/README.md) · [更新日志](CHANGELOG.md) · [参与贡献](CONTRIBUTING.md)

![WeKBGo-Harness 知识库管理页，包含置顶、收藏和最近访问](docs/images/harness-overview.png)

## 版本与下载

**[0.10.4 正式版](https://github.com/somnifex/wekbgo-harness/releases/tag/v0.10.4)**　[下载 Windows x64 插件](https://github.com/somnifex/wekbgo-harness/releases/download/v0.10.4/wekbgo-harness-0.10.4.tgz) · [PDF 手册](https://github.com/somnifex/wekbgo-harness/releases/download/v0.10.4/wekbgo-harness-user-guide-0.10.4.pdf) · [离线 HTML 手册](https://github.com/somnifex/wekbgo-harness/releases/download/v0.10.4/wekbgo-harness-user-guide-0.10.4.html) · [SHA256SUMS](https://github.com/somnifex/wekbgo-harness/releases/download/v0.10.4/SHA256SUMS)

本版更新知识库首页、任务中心、设置和阅读面板。可从首页直接新建知识库、导入资料，在窄窗口中切换分组、查看任务和核对原文。

[版本变化](CHANGELOG.md#wekbgo-harness-01042027-01-01) · [正式版校验值](docs/harness/README.md#0104-发行验证记录) · [升级与回退](docs/harness/user-guide.md#如何升级和回退)

## 功能

- **多库管理**　首页按“置顶”和“我的知识库”分组，卡片显示库名、描述和已获取的文档统计。可按名称、描述或目录搜索，按最近访问或名称排序。切换管理库不影响对话选库或后台任务。
- **按对话选库**　默认不选，可单选或跨库查找。结果标注来源，写入时只操作指定的库。
- **检索与阅读**　组合 SQLite 全文检索与向量检索，按目录或标签筛选，回到原文核对章节、页码和表格。
- **导入与整理**　多选文件或递归导入文件夹，先保存整批原件和目录结构，再后台解析。进度可折叠并显示逐项阶段和失败原因，待复核文件可直达页图。支持失败重试、收件箱归档、重复笔记整理、链接修复和版本恢复。
- **文档管理**　在目录树中浏览，按类型、处理状态和多个标签筛选，按名称或更新时间排序。每页默认 50 条，可改为 30 或 100 条。
- **笔记与原件**　在管理页新建和编辑 Markdown，查看 PDF 和图片，批量移动、重新解析或移入回收站。回收站位于库内的隐藏目录，恢复时不会覆盖同名文件。
- **任务中心**　跨库查看当前进度，按文件回查解析报告。切库不停止任务。离页时已保存的文件可继续解析，未传完的文件需重新选择。
- **图片检索**　在智能解析中开启图片分离后，可按画面内容检索插图、核对原页，在对话中引用图片。图表描述保留可辨读数、单位和变化趋势。复杂流程图概括主要节点、分支及结果。
- **识别与复核**　按需使用 DSH 视觉模型识别扫描页和图片。支持逐页核对、跳过与撤销，可对照原页[校正图片描述](docs/harness/user-guide.md#人工校正图片描述)和 PDF 正文并更新索引。表格或表单识别有误时，可改用纯文字转录当前页或全文。[转录失败后](docs/harness/user-guide.md#转录失败后继续使用知识库)仍可检索已索引内容。

[图片分离与智能理解](docs/harness/user-guide.md#分离与检索插图)默认关闭。开启后可用图中内容检索插图、对照关联正文和 PDF 原页，在对话中引用图片。

## 快速开始

### 安装插件

以下示例适用于 **Windows x64**，已在 DeepSeek Harness（DSH）`0.4.0-rc.1` 上验证。请先安装 DSH 桌面版。详细步骤见[图文用户手册](docs/harness/user-guide.md)，同版 HTML 和 PDF 可独立离线阅读。

1. 从[发行版](#版本与下载)下载 `wekbgo-harness-0.10.4.tgz`，用同版 `SHA256SUMS` 核验，**无需解压**。
2. 按住 Shift 并右键单击压缩包，复制文件路径。
3. 在 DSH 打开 **插件 → 添加插件**，粘贴路径，去掉首尾的双引号，点 **安装 → 立即启用**。

**从旧版升级**　等待任务完成，停用插件，等组件显示 **已关闭** 后退出 DSH，[备份配置和完整知识库](docs/harness/user-guide.md#如何升级和回退)。重新打开 DSH，保持旧版停用，再添加新版包。若更新提示 `ERR_PNPM_EPERM`，参见[排障步骤](docs/harness/user-guide.md#遇到问题时先检查什么)，请保留 `.wekbgo` 目录。

### 添加资料

在 DSH 侧栏打开 **WeKBGo 知识库**。新配置默认使用当前用户的 `~/WeKnowledge`，也可选择 **新建知识库** 并指定已有文件夹。已有配置中保存的目录保持不变。打开目标库后，点击 **导入文件** 多选文件、点击 **导入文件夹**，或将文件和文件夹拖入管理页。核对清单后确认导入，原件保存到当前库的“资料”目录，文件夹层级保持不变。也可直接将 Markdown 笔记放入库内。

Windows 下可使用普通账号运行，无需安装系统服务。遇到原生程序启动失败时，可在 **知识库设置 → 基本信息** 核对加载版本，并按需启用默认关闭的 **Windows 兼容模式**。适用范围和关闭方式见[Windows 启动与兼容性](plugins/wekbgo-harness/README.md#windows-启动与兼容性)。

### 在对话中检索

选择支持插件工具的标准模式，点击输入栏的 **知识库**，勾选一个或多个库并确认。例如：

> 在所选知识库中查找离心泵的巡检周期，引用原文并标注库名、文件路径和页码。

新会话默认不选库。管理页打开的库不会自动加入对话。写入前请核对目标库和路径。详见[会话选择与工具范围](plugins/wekbgo-harness/README.md#在对话中使用资料)。

## 可选组件

新库默认使用智能解析，旧库保留原设置。单独调高识别质量时，视觉模型仍可跟随全局。旧库可用[恢复模型继承](docs/harness/user-guide.md#配置文档解析和文字识别)单独切回全局模型。Windows x64 主包包含 PDF 读取、页图渲染、图片处理和中文 BGE 模型。离线 OCR、Office 解析和 BGE 向量运行依赖可[按需安装](plugins/wekbgo-harness/README.md#文字识别与可选本地组件)或[自行生成离线包](plugins/wekbgo-harness/components/README.md#生成离线包)。旧版 Office 格式还需要 LibreOffice。

检索也可接入 Ollama 或 OpenAI 兼容的嵌入服务。更换向量模型后需为各库重建索引。详见[向量检索与回退](plugins/wekbgo-harness/README.md#向量检索)。

## 数据与隐私

- 笔记和原件保存在本地。隐藏目录 `.wekbgo` 包含索引、解析缓存、断点和笔记历史。升级前停用插件，备份 DSH 配置和完整知识库目录。
- **移除登记** 保留磁盘文件。**永久删除** 需输入库名确认，会删除整个目录及全部内容。清空选库不会删除已进入对话历史的内容。
- 检索结果会交给当前聊天模型。远程嵌入和重排可能发送查询、资料或候选片段；远程解析只传图片和必要上下文，PDF 在本机渲染，禁止发送 PDF 原件和分片。授权前请核对范围与接收方，密钥交由 DSH 托管。

## 源码构建

需要 Go 1.26 或更新版本、支持 CGO 的 C 编译器、npm，以及符合[插件清单](plugins/wekbgo-harness/package.json)要求的 Node.js。Windows 构建还需要 MinGW 的 `windres`，用于嵌入普通权限运行的应用清单。

~~~powershell
git clone https://github.com/somnifex/wekbgo-harness.git
cd wekbgo-harness/plugins/wekbgo-harness
npm test
npm pack
~~~

首次构建会下载并校验 BGE 模型。生成的 `.tgz` 仅适用于构建主机的操作系统和架构。离线构建和测试见[贡献指南](CONTRIBUTING.md#插件开发)。本仓库还保留了[独立服务端](SERVER.md)及共享解析代码，两者的部署和版本管理相互独立。

## 参与贡献

欢迎提交 [Issue](https://github.com/somnifex/wekbgo-harness/issues) 和 Pull Request。请先阅读[贡献指南](CONTRIBUTING.md)，提供最小复现步骤，并从样本、截图和日志中移除个人信息及凭据。

## 许可证

本项目使用 [MIT + NO CLAUDE（MITNC-1.0）](LICENSE)，包含特定主体和用途限制，并非标准 MIT 许可证。源自 [Tencent/WeKnora](https://github.com/Tencent/WeKnora) 的代码保留[原许可及第三方声明](LICENSE-WeKnora)。另见 [Lucide 图标许可](plugins/wekbgo-harness/lib/LUCIDE-LICENSE.txt)和 [BGE 模型来源](plugins/wekbgo-harness/README.md#模型来源)。
