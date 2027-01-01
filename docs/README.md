# WeKBGo-Harness 文档

[项目首页](../README.md) · [更新日志](../CHANGELOG.md) · [参与贡献](../CONTRIBUTING.md)

## 个人知识库插件

从[图文用户手册](harness/user-guide.md)开始：[安装插件](harness/user-guide.md#安装插件) → [导入文件](harness/user-guide.md#导入文件和文件夹) → [对话选库](harness/user-guide.md#在对话中选择资料)。离线分发请使用同版本的 HTML 或 PDF，生成方法见[手册维护](../CONTRIBUTING.md#插件手册维护)。

| 任务 | 参考资料 |
| --- | --- |
| 首次使用 | [安装插件并检索资料](../README.md#快速开始) · [安装离线组件](../plugins/wekbgo-harness/components/README.md) |
| 管理与选库 | [添加本地目录](../plugins/wekbgo-harness/README.md#管理本地目录) · [在对话中选择一个或多个知识库](../plugins/wekbgo-harness/README.md#在对话中使用资料) |
| 升级与排障 | [备份与回退](harness/user-guide.md#如何升级和回退) · [Windows 更新报错](harness/user-guide.md#遇到问题时先检查什么) · [转录失败后继续检索](harness/user-guide.md#转录失败后继续使用知识库) |
| Windows 启动 | [普通用户权限、兼容模式与启动诊断](../plugins/wekbgo-harness/README.md#windows-启动与兼容性) |
| 文档管理 | [目录与筛选](harness/user-guide.md#浏览目录和筛选文档) · [任务中心](harness/user-guide.md#跨库查看任务与恢复上传) · [移动与恢复](harness/user-guide.md#移动批量处理和回收站) |
| 导入原件 | [导入、取消与恢复任务](../plugins/wekbgo-harness/README.md#导入与任务) · [文档解析与 MinerU](../plugins/wekbgo-harness/README.md#文档解析) |
| 检索资料 | [选择向量模型、重建与回退](../plugins/wekbgo-harness/README.md#向量检索) · [完全权限下的检索与审批](harness/user-guide.md#在对话中选择资料) · [会话工具](../plugins/wekbgo-harness/README.md#会话工具) |
| 保护数据 | [备份与外部服务](../README.md#数据与隐私) · [模型来源](../plugins/wekbgo-harness/README.md#模型来源) |
| 插件界面设计 | [设计规范、组件用法和验收清单](../design.md) |
| 开发与发布 | [构建与测试](../CONTRIBUTING.md#插件开发) · [0.10.4 发行验证与摘要](harness/README.md#0104-发行验证记录) · [发布与回退](harness/release.md) |
| 图片 | [分离与检索插图](harness/user-guide.md#分离与检索插图) · [查看图片与原页](harness/user-guide.md#查看图片与原页) · [只有插图位置时如何查看](harness/user-guide.md#只有插图位置时如何查看) |
| 近期验证 | [0.10.3](harness/README.md#0103-发行验证记录) · [0.10.2](harness/README.md#0102-发行验证记录) · [0.10.1](harness/README.md#0101-发行验证记录) · [0.10.0](harness/verification-0.10.0.md) · [0.9.0](harness/verification-0.9.0.md) |
| 历史验证 | [0.8.3](harness/verification-0.8.3.md) · [0.8.2](harness/verification-0.8.2.md) · [0.8.1](harness/verification-0.8.1.md) · [0.8.0](harness/verification-0.8.0.md) · [0.7.0](harness/verification-0.7.0.md) · [0.5.0](harness/verification-0.5.0.md) · [0.4.0](harness/verification-0.4.0.md) |
| 早期验证与基准 | [0.3.0](harness/verification-0.3.0.md) · [0.2.2](harness/verification-0.2.2.md) · [0.2.0](harness/verification-0.2.0.md) · [0.1.0 测试与检索基准](harness/verification-0.1.0.md) · [原始耗时数据](harness/benchmark.csv) |

## WeKBGo 服务端

下列资料适用于[独立部署的服务端](../SERVER.md)。安装 DSH 插件无需准备 Docker、数据库服务或[部署环境文件](../.env.example)。

| 任务 | 操作指南 |
| --- | --- |
| 首次安装 | [准备源码](../SERVER.md#快速开始) → [配置环境](deployment.md#初次配置) → [启动服务](deployment.md#启动与检查) → [创建管理员](deployment.md#首位系统管理员) |
| 使用知识库 | [建库与首次检索](getting-started.md) · [切换与置顶](getting-started.md#切换与置顶知识库) · [切换主题](getting-started.md#切换主题) · [图库设置](getting-started.md#图库设置) |
| 团队协作 | [分配权限](permissions.md#给团队分配权限) · [选择角色模板](permissions.md#选择角色模板) · [核对权限变更](permissions.md#核对权限变更) · [可见范围与发布](permissions.md#可见范围与发布) · [交接与注销](permissions.md#交接与注销) |
| 接入应用 | [授权给应用](permissions.md#给应用和-mcp-客户端授权) · [REST API 示例](integrations.md) · [代用户调用](integrations.md#应用代用户调用) · [MCP 客户端](integrations.md#连接-mcp-客户端) |
| 运行维护 | [端口与服务](deployment.md#端口与服务) · [子路径部署](deployment.md#子路径部署) · [备份与恢复](deployment.md#备份与恢复) · [故障排查](deployment.md#故障排查) |
| 切换版本 | [更新与回退](deployment.md#更新与回退) · [从 v0.10.1 及更早版本迁移](../CHANGELOG.md#部署与回退) · [发布前检查](../CONTRIBUTING.md#发布前检查) |

默认部署可直接打开 [WeKBGo 使用指南](http://localhost:18080/help.html)。使用子路径部署时，请保留站点前缀，例如 `/wekbgo/help.html`。

### 服务端开发与维护

| 模块 | 参考资料 |
| --- | --- |
| 参与开发 | [本地环境](../CONTRIBUTING.md#本地开发) · [回归测试](../CONTRIBUTING.md#回归测试) · [提交前检查](../CONTRIBUTING.md#提交前检查) |
| 共享代码 | [WeKnora 适配验证记录](weknora/verification.md) · [上游许可](../LICENSE-WeKnora) |
| 接口契约 | [API 手册](api.md) · [全部 REST 接口](api-index.md) · [Swagger JSON](swagger.json) · [Swagger YAML](swagger.yaml) · [生成与验证](../CONTRIBUTING.md#接口和文档) |
| 前端 | [标志与主题](design/branding.md) · [来源定位测试](../frontend/tests/source-locate/README.md) |
| 导入与解析 | [数据源连接器](../internal/datasource/README.md) · [DocReader](../docreader/README.md) · [离线安装包](../packages/README.md) · [图片处理管线](design/image-pipeline-naming.md) |
| 权限与服务 | [权限架构](design/permission-architecture.md) · [进程内事件](../internal/event/README.md) |
| 检索与引用 | [模型上下文标识](../internal/modelcontext/README.md) · [繁简转换词典来源](../internal/textconv/data/README.md) |
