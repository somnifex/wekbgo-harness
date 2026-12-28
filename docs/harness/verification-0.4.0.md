# WeKBGo-Harness 0.4.0 验证记录

[图文用户手册](user-guide.md) · [插件参考](../../plugins/wekbgo-harness/README.md) · [发布指南](release.md) · [上版验证](verification-0.3.0.md)

## 交付范围

0.4.0 待发布。Windows x64 本地归档位于 `dist/wekbgo-harness/0.4.0/`，目录中的 `SHA256SUMS` 覆盖以下三个附件。主包内含插件、原生程序、两份技能、量化中文 BGE 模型和许可。可选 Python 组件需按[组件说明](../../plugins/wekbgo-harness/components/README.md)单独准备。

| 附件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `wekbgo-harness-0.4.0.tgz` | 39634149 | `b30b8fca8b04ad7ab3242ec5e161d4fc85deb2786fef31220fc4dc4eae539c90` |
| `wekbgo-harness-user-guide-0.4.0.html` | 1366419 | `6fbfbcea899f7685bad6a66faea57fbbcd4086b0451fa447aba540f9a4e7de69` |
| `wekbgo-harness-user-guide-0.4.0.pdf` | 1312567 | `6fa042b65d25c5c98adb9f9536fbfcaac5d62a7843ddf3213347732125f73bdd` |

包内程序 `bin/wekbgo-harness.exe` 为 x64，嵌入 `asInvoker` 清单，SHA-256 为 `ed1c184527b2df38280dda47c556b6641c066c9737dab137162d399f0b9d99d0`。模型和分词器的摘要与包内 `model/manifest.json` 一致。使用 Go 1.27.1、GCC 13.2.0 和 GNU windres 2.42 在独立输出目录复建，程序与归档中的 EXE 逐字节一致。验收时请使用上表中的摘要区分同名测试包。

## 验证结果

2026-12-28 在 Windows x64、DeepSeek Harness 0.4.0-rc.1 和 Node.js 24.22.3 下使用隔离配置与合成资料验证。升级测试采用[正式版 0.3.0](verification-0.3.0.md#交付范围) 的归档包。

| 验证范围 | 结果与边界 |
| --- | --- |
| 自动化 | Go 短测和静态检查通过，Node 60 项通过。包内 28 个文件逐一比对，原生程序、安装包和两份手册的 SHA-256 已核对。 |
| 生命周期 | Electron 宿主测试覆盖对话释放后本地重建完成、同库导入期间拒绝对话重建和写入。Node 覆盖撤权、关库、重启、取消和终态。离页只继续处理已保存的原件，未完成上传需重新选择。 |
| 上传 | 预检和写入拒绝超过 16 MiB 的 Markdown，旧库仍能浏览。空文件不占用路径，文件与目录冲突覆盖两种顺序和跨页。确认和启动的回执丢失时复用提交，刷新后原件只上传一次。10,000 项预检分 40 段，上传进度刷新间隔至少 100 毫秒，未测 10,000 份原件端到端吞吐。 |
| 任务与审批 | 按库显示活动。按路径和修订关联本批及最近 200 个导入路径。关闭面板并重启后可按编号复核较早任务，拒绝不匹配的文件或页码。无会话视觉模型通过模拟宿主验证。外发审批继续生效。 |
| 文档与操作 | 隔离 Web 验证目录折叠和切换、标签筛选、分页设置不换实例、任务中心、Markdown 新建编辑、移动改名、回收恢复、批量重解析、PNG 解码、跨 1 MiB 的 PDF 原件和本地页图。Go 和 Node 覆盖历史迁移、同名保护、旧修订、确认重放、部分失败、停止余项及保存后索引失败提示。 |
| 安装与界面 | 隔离 DSH 全新安装、图形界面启用及从正式版 0.3.0 原地升级通过，保留配置、任务、笔记和检索。重载失败回滚、重启、停用和卸载保留原文通过。慢速解析使用本机 HTTP 模拟 MinerU，未验证生产服务或在线模型效果。管理页通过 375、820、1280 像素布局检查。 |
| 手册 | 离线 HTML 的 17 个目录项均跳转成功，28 张内嵌截图载入，外部请求为零。360、390、768、1280 像素均无横向溢出。18 页 A4 PDF 已用 Poppler 渲染，逐页检查了中文、图文分页和页脚。 |

### 文档浏览基准

以下数据来自本版开发期间的基准测试。在 AMD Ryzen 7 8745H 上使用 50 个目录下的合成短 Markdown 笔记。每种规模运行一次，以毫秒记录 Go 核心耗时。首次读取强制刷新元数据，第二页和后续操作复用同一进程的缓存。结果不包含浏览器绘制、真实大文件或在线模型耗时。

| 笔记数 | 首次 50 条 | 第二页 | 缓存 30 条 | 缓存 50 条 | 缓存 100 条 | 目录 | 标签 | 最近更新 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1,000 | 314.4 | 4.24 | 4.83 | 4.19 | 5.30 | 4.12 | 4.04 | 4.63 |
| 3,500 | 968.9 | 10.12 | 11.73 | 12.37 | 8.06 | 6.56 | 8.07 | 9.58 |
| 10,000 | 2,774 | 23.30 | 28.12 | 21.49 | 21.11 | 12.20 | 29.59 | 32.21 |

在 10,000 篇样本上，独立计时的目录遍历约 7.6 毫秒、读取正文约 2,394 毫秒、对内存中的正文计算摘要约 7 毫秒、按时间排序约 5.9 毫秒。首屏 JSON 序列化在三组中均低于 1 毫秒。各项单独执行，不能相加推算首屏耗时。缓存校验路径、大小和修改时间，5 分钟后重读。外部程序保留大小及时间戳时，可手动刷新目录。已索引的大型二进制文件首次核对摘要仍需读盘。

~~~powershell
go test -tags sqlite_fts5 ./internal/harness -run '^$' -bench '^BenchmarkBrowse$' -benchtime=1x -count=1
~~~

## 已知问题

- 大库首次加载需要读取笔记内容，大型原件首次校验摘要也需要读盘。外部工具若同时保留文件大小和修改时间，目录可能暂时显示旧内容，可手动刷新。
- 退出网页会中止尚未传完的文件。返回原库后先核对任务和已保存项，再选择剩余文件。重启宿主后需手动重试中断的任务。
- 回收站仍占用磁盘，永久删除整个库会一并删除其中的文件。0.3.0 没有回收站入口，回退前请先恢复需要保留的文件，参见[升级与回退](user-guide.md#如何升级和回退)。

[0.3.0 的已知问题](verification-0.3.0.md#已知问题)保留在历史记录中。本版针对超限笔记、路径冲突、回执丢失、同库任务互斥、按文件查报告和大批次进度刷新做了回归验证。

## 验证边界

Windows 兼容模式仅在显式开启时给原生子进程设置 `__COMPAT_LAYER=WIN8RTM`。环境传递已通过单测，但本次未在发生异常的终端防护环境复测。该开关可能缓解特定终端环境的启动问题，无法据此确认安全软件与 Go 运行时冲突的根因。

会话首条消息使用离线模型适配器，目录选择和审批决定由测试模拟。慢解析响应来自本机模拟服务。本次未重新验证实际 MinerU 部署、在线模型效果、可选 Python 组件安装及性能。

历史版本的在线模型、解析效果和性能结果不能视为本版的重新验证。历史记录见 [0.3.0](verification-0.3.0.md)、[0.2.2](verification-0.2.2.md)、[0.2.0](verification-0.2.0.md)、[0.1.0](verification-0.1.0.md)及[基准数据](benchmark.csv)。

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
node test/install-smoke.mjs
$env:WEKBGO_UPGRADE_FROM = (Resolve-Path '../../dist/wekbgo-harness/0.3.0/wekbgo-harness-0.3.0.tgz').Path
node test/install-smoke.mjs --web
Remove-Item Env:WEKBGO_UPGRADE_FROM
~~~

旧包升级回归可通过 `WEKBGO_UPGRADE_FROM` 指定待验证的历史 `.tgz` 绝对路径。可选解析、OCR、布局及性能用例见[专项回归命令](verification-0.2.0.md#复现)。
