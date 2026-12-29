# WeKBGo-Harness 0.5.0 验证记录

[图文用户手册](user-guide.md) · [插件参考](../../plugins/wekbgo-harness/README.md) · [发布指南](release.md) · [0.4.0 历史候选](verification-0.4.0.md) · [0.3.0 正式版](verification-0.3.0.md)

## 交付范围

2026-12-28 在 Windows x64 和 DeepSeek Harness 0.4.0-rc.1 上完成隔离安装验收。已覆盖的本地操作中没有遗留可复现的 P0 数据损坏、越权或 P1 核心流程阻断。[0.5.0 正式版](https://github.com/somnifex/wekbgo-harness/releases/tag/v0.5.0) 于 2026-12-29 发布，归档于 `dist/wekbgo-harness/0.5.0/`。升级与回退见[备份说明](user-guide.md#如何升级和回退)。

| 附件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| `wekbgo-harness-0.5.0.tgz` | 39675602 | `48d46dcc7dc9a9a44697a493096743f2497efb2e3bf0fa9d9fa1f2ec281d6d08` |
| `wekbgo-harness-user-guide-0.5.0.html` | 1589482 | `169203bd2063d310bcd679eb44e2493de12537eb0fce0e40f4c18bda1bfc1cee` |
| `wekbgo-harness-user-guide-0.5.0.pdf` | 1465366 | `c0c04d645cc3797514126e3756fb47cdb3628969f478ae294ac29a3c76d589ee` |

主包共 28 个文件，已逐一核对构建目录和包内容。安装后的客户端、插件库与原生程序和包内一致。EXE 包含 `asInvoker` 清单，SHA-256 为 `3131cbe5eb67af360f65518136675ac5cff7b3171bf837b80a6393505561593a`。模型、分词器和许可摘要与清单一致。包内保留两份技能及许可。可选 Python 组件按[组件说明](../../plugins/wekbgo-harness/components/README.md)单独准备。

## 验证结果

下表记录 DSH 桌面版宿主和 Chrome 中实际安装后的操作。截图仅采用示例资料。额外的 Go 短测、go vet 及 Node 60 项检查通过。

| 操作与复现步骤 | 实测结果 |
| --- | --- |
| [添加插件](../images/harness-user/install.png)、启用、建库，再从 0.3.0 和 0.4.0 升级，独立恢复旧备份 | 保留配置、笔记、任务与检索。重载失败回滚、重启、禁用和卸载保留原文通过。 |
| 两个会话选择不同资料库，运行工具后清空选择，另开窗口切库 | 会话隔离、忙时拒绝改选、清空撤权、跨库后台处理及重新登记通过。 |
| 多选、文件夹递归和拖拽导入，检查重名、跳过项、刷新与重试 | [预检](../images/harness-user/preview.png)及[结果](../images/harness-user/result.png)可核对，已保存原件可复用。375 像素宽时收起进度后最后一行可见。 |
| 扫描件处理途中取消，重试至第 5 页时强制退出隔离宿主，再启动并重试 | 取消约 315 毫秒。重启显示中断，复用 5 页，最终 50 页均有处理记录，原件摘要一致。恢复过程中查询另一份已完成资料，两个模式各 100 次均命中。 |
| 在缺少 OCR 的环境打开[复核列表](../images/harness-user/review-summary.png)，跳页、键盘翻页、返回、继续、确认并单页重试 | [阅读器](../images/harness-user/review.png)返回后焦点回到页码选择器，继续时恢复位置。连续翻阅 20 页，重试单页复用另外 49 页。375 到 1920 像素的抽测视口未发现面板横向溢出。 |
| 从搜索结果打开单页 PDF，再打开多页文本第 22 页，向后再向前翻页 | 单页显示正文，无多余下一页。多页能从第 22 页到第 23 页再返回第 22 页，返回列表可继续检索。 |
| 编辑后关闭并[保留草稿](../images/harness-user/draft.png)，重启再打开。两窗口先后保存同一笔记 | 草稿跨重启恢复。后保存窗口显示最新磁盘版本并保留本窗口文字，未覆盖先保存的内容。 |
| 同一路径分别写入两版并移入[回收站](../images/harness-user/trash.png)，预览后分别改名和原位恢复 | 两条记录可区分，恢复后分别读取，内容与所选版本一致。 |
| 断网打开 HTML，检查目录、图片和宽度，逐页检查 PDF | 19 个目录目标及 31 张内嵌图片可用。375、820、1366 像素无横向溢出。PDF 共 20 页，已检查中文、书签、截图分页和页脚。 |

### 实际 PDF 批量验收

用户提供的 114 份 PDF 以编号副本在隔离库中导入，共 411,668,334 字节。114 份原件的 SHA-256 均匹配，按 50 条分页可取回全部 114 条。逐份核对页数与连续页码，共 8,350 页。99 份处理完成，15 份有待复核项，无文件处理失败。

| 页面结果 | 页数 | 核对方式 |
| --- | ---: | --- |
| 已索引 | 8,313 | 核对逐份报告，抽查搜索定位、正文与翻页 |
| 待复核 | 32 | 按报告逐页核对页码、原因并渲染，暂不参与检索 |
| 空白 | 3 | 原页灰度缩略图未发现深色像素 |
| 仅页眉或页脚 | 2 | 原页灰度缩略图的深色像素仅出现在上下边缘 |

50 页扫描样本有 45 页已索引，4 页待复核，1 页空白。抽查第 1、3、12、50 页的文本回读和定位。以上核对验证处理覆盖范围，无法据此推算逐字识别准确率。真实文档、检索词和测试配置均未放入交付物。

### 检索回归与耗时

旧候选在大量相似词项中漏掉第 22 页的连续英文短语。修复后对同一库重查，关键词与混合检索均将该页排到第一。共抽取 8 个查询，两个模式合计 16 次，14 次目标页排第一，2 次排第二，均可回读。另用 80 份相似文本检查标点、候选数量、目录过滤和待发布版本隔离。

在本机 DSH 管理接口中依次发出请求，每项 100 次，按升序取第 95 个值，单位为毫秒。大库轮换 4 个短语，页图轮换同一 PDF 的前 40 页。计时前已完成浏览器登录和查询预热，关闭浏览器后保留宿主，逐次释放响应。数值不含界面绘制。

| 场景 | 目录 | 历史 | 状态 | 正文 | 页图 | 关键词 | 混合 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 114 份，默认进程配置 | 8 | 5 | 5 | 51 | 234 | 40 | 478 |
| 114 份，测试进程设置 GOMAXPROCS=2、GOMEMLIMIT=400MiB | 7 | 4 | 4 | 54 | 224 | 38 | 449 |
| 2 份，扫描恢复期间 | 14 | 10 | 11 | — | — | 14 | 29 |

## 已知问题

- 早期压力测试遇到系统内存不足、宿主连接中断、页图与混合查询请求失败，具体关联未确定。串行重跑升级、恢复和两组大库测试均通过。桌面资源紧张时的稳定性仍有限，未将失败批次纳入上表。
- 待复核页需人工核对，确认标记不会把不可靠的文字加入索引。时长和检索排名随文档内容、组件和机器负载变化。关闭页面时未上传的资料需重新选择。
- 生产 MinerU 和在线模型效果没有实测。远程慢解析使用本机模拟服务，会话首条消息采用离线适配器。未重新验证特定终端防护软件下的兼容模式或在线服务计费。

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
$env:WEKBGO_UPGRADE_FROM = (Resolve-Path '../../dist/wekbgo-harness/0.4.0/wekbgo-harness-0.4.0.tgz').Path
node test/install-smoke.mjs --web
Remove-Item Env:WEKBGO_UPGRADE_FROM
~~~

旧包升级回归可通过 `WEKBGO_UPGRADE_FROM` 指定待验证的历史 `.tgz` 绝对路径。可选解析、OCR、布局及性能用例见[专项回归命令](verification-0.2.0.md#复现)。

## 0.7.0 候选验证记录

候选版目标平台为 Windows x64，宿主 DeepSeek Harness 0.4.0-rc.1。Node 67 项、Go 全量测试和 go vet 通过。针对新建的 0.7.0 归档，已在本机隔离 DSH 中运行完整安装回归，覆盖安装、重启、失败回滚、禁用、卸载后保留原件、从 0.5.0 升级和独立恢复。--web 流程覆盖含文字页、扫描页、混合页、空白页、图表和表格，智能解析、授权确认、拒绝、撤销、复核、页图和本机模拟 MinerU 均通过。Web 会话隔离、跨库后台解析、凭据回显、批量导入、分页、拖拽、窄屏和检索流程通过。0.7.0 离线 HTML 在 375、820 和 1366 像素宽度下通过检查，目录 19 项、内嵌图片 33 张。PDF 共 20 页，已检查文本、截图数量和页脚，并抽查整体缩略图。

以下在线 Qwen、离线 OCR 和 Browser-only 专项结果来自已验证的 0.6.0 最终候选包，不能视为 0.7.0 的新在线服务实测。使用归档 SHA-256 为 10b4add6a193533555c5c39485e979eab86cd59e977230cc0f6234239addf9b5 的 0.6.0 包完成 Qwen 在线实测。Qwen4-35B-A3B 对合成 PDF 第 2、4 页返回 HTTP 200，嵌入维度为 4096，混合检索结果包含 rerank 通道。启用离线 OCR 的 DSH 回归确认扫描页可读回文字且未调用视觉模型。Browser-only 专项通过页图许可、复核、能力检测、撤权和返回原页。0.7.0 重新打包沿用了已核验的原生程序和模型资产，包内摘要与 SHA256SUMS 已重新核对。第三方 DSH 视觉适配器的整件 PDF 解析能力仍未覆盖。

| 候选附件 | 字节数 | SHA-256 |
| --- | ---: | --- |
| wekbgo-harness-0.7.0.tgz | 51514703 | 3284d40258efead30b93f7935ee63385e658bb1b916ad551a1487cb121cf22fe |
| wekbgo-harness-user-guide-0.7.0.html | 1765842 | c7914429a821b3fe9edddceecfd72799081bf14ca15485ecd1a71e9fe6f3bebc |
| wekbgo-harness-user-guide-0.7.0.pdf | 1559802 | f35b849d7be461a79f0707de8e9baeae1f5bd52f6f769fd016ac7f6e07d50614 |
