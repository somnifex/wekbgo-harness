# WeKBGo-Harness 发布指南

[项目首页](../../README.md) · [更新日志](../../CHANGELOG.md) · [贡献指南](../../CONTRIBUTING.md) · [验证记录](README.md)

## 版本与附件

当前 0.7.0 是候选构建。插件仍兼容 DSH 0.4.0-rc.1，验证记录与正式附件见[验证记录](README.md#0.7.0-候选验证记录)。0.6.0 候选附件保留在历史归档中。

插件版本以 [package.json](../../plugins/wekbgo-harness/package.json) 为准。根目录 `VERSION`、前端版本和 Swagger 契约属于独立服务端，不随插件升级。**0.7.0 候选版** 的目标平台为 Windows x64，验证宿主为 DeepSeek Harness 0.4.0-rc.1。本版准备主包、两种格式的[用户手册](user-guide.md)和校验清单。

发布附件在仓库根目录按 `dist/wekbgo-harness/<版本号>/` 存放，不纳入 Git。每个版本的目录独立，不能用旧版的 `SHA256SUMS` 校验新包。

| 附件 | 内容 |
| --- | --- |
| `wekbgo-harness-0.7.0.tgz` | DSH 插件、原生程序、两份技能、中文 BGE 模型及许可 |
| `wekbgo-harness-user-guide-0.7.0.html` | 独立 HTML，内嵌操作截图，可离线阅读 |
| `wekbgo-harness-user-guide-0.7.0.pdf` | A4 用户手册，带目录、书签和页码 |
| `wekbgo-components-win-x64-cp312.zip` | 可选的本地文档、OCR 和向量依赖，适用于 DSH 桌面版 CPython 3.12 |
| `SHA256SUMS` | 当前目录待分发附件的 SHA-256 摘要 |

## 构建与验证

1. 依据[插件开发](../../CONTRIBUTING.md#插件开发)准备依赖、运行 Go 短测、静态检查和 Node 测试。核对插件版本、安装示例、兼容范围和[更新日志](../../CHANGELOG.md)。当前候选附件已归档在 `dist/wekbgo-harness/0.7.0/`。
2. 从仓库根目录执行以下命令。构建会编译原生程序并校验模型。测试使用独立的临时配置，不要使用个人知识库。

~~~powershell
node scripts/build-harness-guide.mjs
Set-Location plugins/wekbgo-harness
npm pack
node test/install-smoke.mjs --smart-only
node test/install-smoke.mjs --browser-only
$env:WEKBGO_UPGRADE_FROM = (Resolve-Path '../../dist/wekbgo-harness/0.5.0/wekbgo-harness-0.5.0.tgz').Path
node test/install-smoke.mjs
Remove-Item Env:WEKBGO_UPGRADE_FROM
~~~

3. 完整检查需要 Windows、DSH 桌面版、Chrome、`playwright-core` 和前端的 `marked`。不带 `--web` 只能覆盖基础安装流程，不能替代会话选库和浏览器验收。按[手册维护](../../CONTRIBUTING.md#插件手册维护)检查截图及两种离线格式。其余测试见[专项回归](README.md#复现)。
4. 如需发布组件，按[组件说明](../../plugins/wekbgo-harness/components/README.md#生成离线包)准备压缩包。在隔离环境验证安装。组件未更改时可复用已核验的归档。
5. 用 `tar -tf` 检查待分发的包。主包须包含模型清单、技能、各项许可及原生程序摘要，不应包含本地配置、测试资料、日志或凭据。Windows EXE 应嵌入 `asInvoker` 清单。若分发组件包，其顶层包含 `install.cmd`、`install.py`、`README.md`、三个依赖清单与 `wheels/`，并需逐一核对摘要。

只调整 JavaScript 或文档且继续使用已经验证的原生程序时，可以执行 `npm pack --ignore-scripts` 重新归档。发布前仍须确认原生程序与目标源码一致，记录 EXE 摘要并完成归档验证。

## 许可与校验

- 主包保留 [MITNC-1.0](../../LICENSE)、[WeKnora 许可及第三方声明](../../LICENSE-WeKnora)、[Lucide 许可](../../plugins/wekbgo-harness/lib/LUCIDE-LICENSE.txt)和模型许可。MITNC-1.0 包含特定主体和用途限制。
- 组件包含 PyMuPDF 1.28.2。公开分发前核对 AGPL 义务或商业授权及其他依赖的分发条件。默认不附组件包；通过许可检查后方可将组件加入下方 `$files`，并同步下载说明和验证记录。

确认附件后在插件目录执行。目标版本目录已存在时停止，避免覆盖历史归档。重新构建同一候选版本时，先将旧候选包及其摘要单独归档。

~~~powershell
$ErrorActionPreference = 'Stop'
$pkg = Get-Content -Raw package.json | ConvertFrom-Json
$out = Join-Path $PWD "../../dist/wekbgo-harness/$($pkg.version)"
$guide = "../../build/$($pkg.name)/$($pkg.name)-user-guide-$($pkg.version)"
$files = @("$($pkg.name)-$($pkg.version).tgz", "$guide.html", "$guide.pdf")
if (Test-Path -LiteralPath $out) { throw "目录已存在：$out" }
$lines = foreach ($file in $files) {
    $hash = Get-FileHash -LiteralPath $file -Algorithm SHA256
    "$($hash.Hash.ToLowerInvariant())  $(Split-Path -Leaf $file)"
}
New-Item -ItemType Directory -Path $out | Out-Null
Copy-Item -LiteralPath $files -Destination $out
[IO.File]::WriteAllLines((Join-Path $out 'SHA256SUMS'), [string[]]$lines, [Text.Encoding]::ASCII)
~~~

## 发布与回退

- [ ] 从最终目录重新校验每个附件。核对[验证记录](README.md#交付范围)中的字节数、摘要、实际验证范围和已知限制。
- [ ] 运行 `git status --short --untracked-files=all` 和 `git diff --check`。确认新增源码、技能、许可、测试和文档截图齐全，附件和临时目录没有进入 Git。
- [ ] 正式发布时将更新日志中的“待发布”改为实际发布日期，同步更新项目首页、验证记录和下载链接。发行说明列出兼容平台、升级步骤、已知限制及回退方法，只附上已通过检查的文件和对应的 `SHA256SUMS`。

升级前等待后台任务完成，停用插件，备份 DSH 配置和每个知识库的完整目录。若需回退到 0.4.0 或 0.3.0，先在 0.5.0 中恢复回收站里要保留的文件，单独保存升级后新增的资料，先将需保留的本地草稿保存为笔记。停用当前插件，在独立目录恢复升级前的配置和数据，用旧版核对笔记、原件和索引。仅变更向量模型时可参照[索引回退](../../plugins/wekbgo-harness/README.md#向量检索)恢复上一代检索配置。

新配置默认目录为 `~/WeKnowledge`，旧配置中已保存的目录继续生效。此前依赖隐式默认目录的用户，可在设置中选择原来的 `~/Knowledge`。Windows 兼容模式默认关闭，保存开关会重启知识库进程，应在当前任务完成后操作。公开发布前先核对[已知问题](README.md#已知问题)，将本次验证记录存入对应版本的历史文档后再开始下一版。
