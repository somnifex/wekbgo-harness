# WeKBGo-Harness

WeKBGo-Harness 是 [DeepSeek Harness](https://github.com/deepseek-ai/deepseek-harness) 的本地知识库插件。把笔记和文档放在自己的文件夹里，在对话中选择要查阅的知识库，检索资料并核对原文。无需部署数据库或 WeKBGo 服务端。

[快速开始](#快速开始) · [使用指南](plugins/wekbgo-harness/README.md) · [文档](docs/README.md) · [更新日志](CHANGELOG.md) · [参与贡献](CONTRIBUTING.md)

![WeKBGo-Harness 知识库管理页，包含置顶、收藏和最近访问](docs/images/harness-overview.png)

## 功能

- **多库管理**：从侧栏打开本地目录，收藏、置顶或按最近访问排序。各库独立保存索引和任务记录。
- **按对话选库**：默认不选，可单选或跨库查找。结果标注来源，写入时只操作指定的库。
- **检索与阅读**：组合 SQLite 全文检索与向量检索，按目录或标签筛选，回到原文核对章节、页码和表格。
- **导入与整理**：保留原件，查看解析进度和待复核页面。支持收件箱归档、重复笔记整理、链接修复和版本恢复。

## 快速开始

### 安装插件

以下示例适用于 **Windows x64**，已在 DeepSeek Harness（DSH）`0.4.0-rc.1` 上验证。请先安装 DSH 桌面版，确认终端可执行 `dsh`。

从 [Releases](https://github.com/somnifex/wekbgo-harness/releases) 下载同一版本的 Windows x64 插件包和 SHA256SUMS。以下以 0.2.2 为例，在下载目录打开 PowerShell，核对安装包摘要后安装。

~~~powershell
$package = 'wekbgo-harness-0.2.2.tgz'
$hash = (Get-FileHash -LiteralPath $package -Algorithm SHA256 -ErrorAction Stop).Hash
if ((Get-Content SHA256SUMS -ErrorAction Stop) -notcontains "$hash  $package") {
    throw '安装包校验失败'
}
dsh plugin add "./$package"
~~~

### 添加资料

在 DSH 侧栏打开 **WeKBGo 知识库**。新配置默认使用当前用户的 `~/WeKnowledge`，也可选择 **新建知识库** 并指定已有文件夹。已有配置中保存的目录保持不变。打开目标库后，点击 **导入文件**，或直接将 Markdown 笔记放入库内。

Windows 下可使用普通账号运行，无需安装系统服务。遇到原生程序启动失败时，可在 **知识库设置 → 基本信息** 核对加载版本，并按需启用默认关闭的 **Windows 兼容模式**。适用范围和关闭方式见[Windows 启动与兼容性](plugins/wekbgo-harness/README.md#windows-启动与兼容性)。

### 在对话中检索

选择支持插件工具的标准模式，点击输入栏的 **知识库**，勾选一个或多个库并确认。例如：

> 在所选知识库中查找离心泵的巡检周期，引用原文并标注库名、文件路径和页码。

新会话默认不选库。管理页打开的库不会自动加入对话。写入前请核对目标库和路径。详见[会话选择与工具范围](plugins/wekbgo-harness/README.md#在对话中使用资料)。

## 可选组件

Markdown、纯文本和默认词形匹配只需主包。0.2.2 主包包含原生程序和 BGE 模型，可选 Python 组件包单独构建。需要本地解析 PDF、Office 文档、扫描件或使用 BGE 语义模型时，可[按需安装依赖](plugins/wekbgo-harness/README.md#本地组件)或[自行生成离线包](plugins/wekbgo-harness/components/README.md#生成离线包)。旧版 Office 格式还需要 LibreOffice。

检索也可接入 Ollama 或 OpenAI 兼容的嵌入服务。更换向量模型后需为各库重建索引。详见[向量检索与回退](plugins/wekbgo-harness/README.md#向量检索)。

## 数据与隐私

- 笔记和原件保存在本地。隐藏目录 `.wekbgo` 包含索引、解析缓存、断点和笔记历史。升级前停用插件，备份 DSH 配置和完整知识库目录。
- 移除知识库登记不会删除磁盘文件。清空选库不会删除已进入对话历史的内容。
- 检索结果会交给当前聊天模型。远程嵌入和重排可能发送查询、资料或候选片段；远程解析可能发送页图或整份原件。授权前请核对范围与接收方，密钥交由 DSH 托管。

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
