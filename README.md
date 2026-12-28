# WeKBGo-Harness

[快速开始](#快速开始) · [使用指南](plugins/wekbgo-harness/README.md) · [文档](docs/README.md) · [更新日志](CHANGELOG.md) · [参与贡献](CONTRIBUTING.md)

WeKBGo-Harness 是 DeepSeek Harness 的个人知识库插件。选择一个本地文件夹，就能在对话中检索资料、核对原文和整理 Markdown 笔记。每个知识库独立使用 SQLite 全文索引和向量索引，无需部署服务端。

## 功能

- **资料导入**　保留原件，支持 PDF、Office 文档和图片。扫描件可使用 OCR，复杂页面可交给视觉模型或 MinerU 解析。
- **混合检索**　组合关键词与向量，按目录或标签筛选。可选本地 BGE、Ollama、OpenAI 兼容嵌入接口及重排服务。
- **原文核对**　从检索结果打开对应章节或页面，查看表格、图片和待复核内容。
- **笔记管理**　将对话保存到收件箱，预览整理建议，修复链接、归档重复笔记或恢复历史版本。

## 快速开始

当前候选版本 **0.1.0** 适用于 **Windows x64**，已在 **DeepSeek Harness 0.4.0-rc.1** 桌面版验证。使用已安装 DSH 的终端运行 `dsh` 命令。

### 1. 安装插件

在 [Releases](https://github.com/somnifex/wekbgo-harness/releases) 中查找对应平台的插件包和 `SHA256SUMS`。若尚无对应附件，请按[源码构建](#源码构建)生成主包。在下载目录运行以下命令，确认输出与清单中的对应摘要一致后再安装。

~~~powershell
Get-FileHash .\wekbgo-harness-0.1.0.tgz -Algorithm SHA256
Get-Content .\SHA256SUMS
~~~

~~~powershell
dsh plugin add ./wekbgo-harness-0.1.0.tgz
~~~

### 2. 创建知识库

在 DSH 的 **插件管理 → WeKBGo-Harness** 中选择一个专用文件夹并保存。默认目录为 `~/Knowledge`。打开 **管理知识库**，可直接浏览文件或通过 **导入文件** 将原件复制到库内的 `资料` 目录。重名文件不会被覆盖。

### 3. 保存并找回一条笔记

在同一会话中依次输入以下两条消息。收到写入确认时，核对保存路径和内容。

> 把“每月第一个工作日检查离心泵出口压力”保存为笔记《设备巡检》，添加“维护”标签。

> 在知识库中查找离心泵的检查时间，引用原文并给出文件路径。

这两步只需要主包。也可以把现有 Markdown 文件放入知识库文件夹，再用混合检索同步并查找内容。

## 文档解析与语义检索

需要 PDF、Office、OCR 或本地 BGE 时，校验并解压 `wekbgo-components-win-x64-cp312.zip`，运行 `install.cmd`，然后重启 DSH。可[按功能安装组件](plugins/wekbgo-harness/components/README.md)。旧版 Office 转换另需 LibreOffice。

| 检索方式 | 所需配置 | 适用场景 |
| --- | --- | --- |
| 本地词形匹配（默认） | 无 | 编号、关键词和相近拼写 |
| 本地语义检索 · BGE | 安装向量组件，选择随包模型 | 用不同表述查找同一概念 |
| Ollama | 本机服务地址、已安装的嵌入模型 | 复用本机模型 |
| OpenAI 兼容接口 | 嵌入地址、模型、宿主托管凭据 | 使用已有模型服务 |

向量索引默认启用。词形匹配采用 1024 维特征哈希，BGE 使用 512 维语义向量。切换模型后需要**重建索引**。详见[检索配置与回退](plugins/wekbgo-harness/README.md#向量检索)。

## 数据与隐私

- 笔记和原件保存在所选目录。隐藏目录 `.wekbgo` 含索引、解析缓存、任务断点和笔记历史。备份前先停用插件，复制整个知识库，包含隐藏文件。
- 会话引用的内容会交给当前聊天模型。远程嵌入服务会收到查询及新增或修改的资料，重排服务会收到查询和候选片段。启用前请确认知识库范围与接收方。
- 远程解析可能发送页图或整份原件。请核对发送范围及调用额度，使用 DSH 的凭据管理功能保存密钥。

## 源码构建

需要 Go 1.26 或更新版本、支持 CGO 的 C 编译器、npm 和符合[插件清单](plugins/wekbgo-harness/package.json)要求的 Node.js。首次构建会下载并校验 BGE 模型。离线模型目录和测试方法见[贡献指南](CONTRIBUTING.md#插件开发)。

~~~powershell
git clone https://github.com/somnifex/wekbgo-harness.git
cd wekbgo-harness/plugins/wekbgo-harness
npm test
npm pack
~~~

生成的 `.tgz` 适用于构建主机的系统和架构。插件源码位于 [plugins/wekbgo-harness](plugins/wekbgo-harness)，原生入口与核心逻辑分别位于 [cmd/wekbgo-harness](cmd/wekbgo-harness) 和 [internal/harness](internal/harness)。仓库保留 [WeKBGo 服务端](SERVER.md) 及共享解析代码。

## 贡献与许可

欢迎提交 [Issue](https://github.com/somnifex/wekbgo-harness/issues) 和 Pull Request。提交问题前请阅读[贡献指南](CONTRIBUTING.md)，移除原件、凭据及个人信息。

本项目沿用 WeKBGo 的 [MIT + NO CLAUDE（MITNC-1.0）](LICENSE)，包含特定主体和用途限制。源自 [Tencent/WeKnora](https://github.com/Tencent/WeKnora) 的代码保留[原许可及第三方声明](LICENSE-WeKnora)。随包 BGE 模型按 [MIT 许可](plugins/wekbgo-harness/README.md#模型来源)分发，离线组件各自适用其许可条款。
