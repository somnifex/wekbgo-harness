# WeKBGo-Harness 发布指南

[项目首页](../../README.md) · [更新日志](../../CHANGELOG.md) · [贡献指南](../../CONTRIBUTING.md) · [验证记录](README.md)

## 版本与附件

[0.10.4 正式版](../../CHANGELOG.md#wekbgo-harness-01042027-01-01)面向 Windows x64，验证宿主为 DeepSeek Harness 0.4.0-rc.1。归档验收和摘要见[验证记录](README.md#0104-发行验证记录)。版本以插件 [package.json](../../plugins/wekbgo-harness/package.json) 为准。根目录 `VERSION`、前端版本和 Swagger 契约属于独立服务端。

发布附件在仓库根目录按 `dist/wekbgo-harness/<版本号>/` 存放，不纳入 Git。每个版本的目录独立，不能用旧版的 `SHA256SUMS` 校验新包。

| 附件 | 内容 |
| --- | --- |
| `wekbgo-harness-0.10.4.tgz` | DSH 插件、原生程序、两份技能、中文 BGE 模型及许可 |
| `wekbgo-harness-user-guide-0.10.4.html` | 独立 HTML，内嵌操作截图，可离线阅读 |
| `wekbgo-harness-user-guide-0.10.4.pdf` | A4 用户手册，带目录、书签和页码 |
| `SHA256SUMS` | 当前目录待分发附件的 SHA-256 摘要 |

本版不分发可选组件包 `wekbgo-components-win-x64-cp312.zip`。组件单独保管，不能混入本版附件目录。

## 归档复验

使用新开的 PowerShell 窗口和合成资料，保持在线模型及外部语料测试变量未设置。按下列顺序逐项运行，等待前一个 DSH 实例退出后再启动下一项。并行验收曾出现重建失败和请求顺序差异，详见[复测记录](README.md#0103-发行验证记录)。依赖见[构建与验证](#构建与验证)。

已有归档时，从仓库根目录运行以下命令。第一步按插件版本检查附件清单、三个文件的字节数与 SHA-256，并与验证记录核对。安装脚本使用 `--archive` 时直接校验并安装归档主包，不需要再次执行 `npm pack`。若分发内容变化，同步更新[核验脚本](../../scripts/verify-harness-release.mjs)和验证记录。

~~~powershell
node scripts/verify-harness-release.mjs
if ($LASTEXITCODE) { throw '归档校验未通过' }
Push-Location plugins/wekbgo-harness
try {
    $env:WEKBGO_SMART_FIXTURES = Join-Path $env:TEMP (New-Guid).ToString()
    python test/vision-fixtures.py $env:WEKBGO_SMART_FIXTURES
    if ($LASTEXITCODE) { throw '样张生成失败' }
    node test/install-smoke.mjs --archive --smart-only --figures
    if ($LASTEXITCODE) { throw '图片解析专项失败' }
    node test/install-smoke.mjs --archive --browser-only --figures
    if ($LASTEXITCODE) { throw '图库操作专项失败' }
    node test/install-smoke.mjs --archive --browser-only --detected
    if ($LASTEXITCODE) { throw '旧缓存图库专项失败' }
    node test/install-smoke.mjs --archive --browser-only --figures --diagnostic
    if ($LASTEXITCODE) { throw '待处理图库专项失败' }
    node test/install-smoke.mjs --archive --browser-only
    if ($LASTEXITCODE) { throw '浏览器专项失败' }
    $env:WEKBGO_UPGRADE_FROM = (Resolve-Path '../../dist/wekbgo-harness/0.10.3/wekbgo-harness-0.10.3.tgz').Path
    node test/install-smoke.mjs --archive --web
    if ($LASTEXITCODE) { throw '升级或 Web 验收失败' }
} finally {
    Remove-Item Env:WEKBGO_UPGRADE_FROM, Env:WEKBGO_SMART_FIXTURES -ErrorAction SilentlyContinue
    Pop-Location
}
~~~

## 构建与验证

1. 依据[插件开发](../../CONTRIBUTING.md#插件开发)准备依赖、运行 Go 短测、静态检查和 Node 测试。核对插件版本、安装示例、兼容范围和[更新日志](../../CHANGELOG.md)。发行附件归档在 `dist/wekbgo-harness/0.10.4/`。
2. 从仓库根目录执行以下命令。构建会编译原生程序并校验模型。测试使用独立的临时配置，不要使用个人知识库。

~~~powershell
node scripts/build-harness-guide.mjs
Set-Location plugins/wekbgo-harness
npm pack
$env:WEKBGO_SMART_FIXTURES = Join-Path $env:TEMP (New-Guid).ToString()
python test/vision-fixtures.py $env:WEKBGO_SMART_FIXTURES
node test/install-smoke.mjs --browser-only
$env:WEKBGO_UPGRADE_FROM = (Resolve-Path '../../dist/wekbgo-harness/0.10.3/wekbgo-harness-0.10.3.tgz').Path
node test/install-smoke.mjs --web
Remove-Item Env:WEKBGO_UPGRADE_FROM, Env:WEKBGO_SMART_FIXTURES
~~~

3. 合成样张需要 Windows 字体以及装有 PyMuPDF 和 Pillow 的 Python。完整检查还需要 DSH 桌面版、Chrome、`playwright-core` 和前端的 `marked`。不带 `--web` 只能覆盖基础安装流程，不能替代会话选库和浏览器验收。按[手册维护](../../CONTRIBUTING.md#插件手册维护)检查截图及两种离线格式。其余测试见[专项回归](README.md#复现)。
4. 如需发布组件，按[组件说明](../../plugins/wekbgo-harness/components/README.md#生成离线包)准备压缩包。在隔离环境验证安装。组件未更改时可复用已核验的归档。
5. 用 `tar -tf` 检查待分发的包。主包须包含模型清单、技能、各项许可及原生程序摘要，不应包含本地配置、测试资料、日志或凭据。Windows EXE 应嵌入 `asInvoker` 清单。若分发组件包，其顶层包含 `install.cmd`、`install.py`、`README.md`、三个依赖清单与 `wheels/`，并需逐一核对摘要。

只调整 JavaScript 或文档且继续使用已经验证的原生程序时，可以执行 `npm pack --ignore-scripts` 重新归档。发布前仍须确认原生程序与目标源码一致，记录 EXE 摘要并完成归档验证。

## 许可与校验

- 主包保留 [MITNC-1.0](../../LICENSE)、[WeKnora 许可及第三方声明](../../LICENSE-WeKnora)、[Lucide 许可](../../plugins/wekbgo-harness/lib/LUCIDE-LICENSE.txt)和模型许可。MITNC-1.0 包含特定主体和用途限制。
- 组件包含 PyMuPDF 1.28.2。公开分发前核对 AGPL 义务或商业授权及其他依赖的分发条件。默认不附组件包；通过许可检查后方可将组件加入下方 `$files`，并同步下载说明和验证记录。

确认附件后在插件目录执行。目标版本目录已存在时停止，避免覆盖历史归档。重新构建同一候选版本时，先将旧候选包及其摘要单独归档。归档后从仓库根目录执行[归档复验](#归档复验)。仅当文件与归档的 SHA-256 一致时，才可清理插件目录的临时 `.tgz` 和 `build/wekbgo-harness/` 下对应的手册副本。保留验收日志和压测快照。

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

- [ ] 功能回归抽取边界文件，检索和问答优先复用快照。压力测试显式选择半量或全量，记录候选包摘要、终态、逐文件结果、内存采样和复核项。
- [ ] 安装归档包并验证原页、图库、描述中的读数检索与纯文本问答。仅重试有问题的图片，无法核实的保留待复核。
- [ ] 运行归档核验脚本、git status --short --untracked-files=all 和 git diff --check，核对附件、文档、源码、测试及许可。发布附件与临时目录不得进入 Git。
- [ ] 正式发布时将更新日志中的“待发布”改为实际发布日期，同步更新项目首页、验证记录和下载链接。发行说明列出兼容平台、升级步骤、已知限制及回退方法，只附上已通过检查的文件和对应的 `SHA256SUMS`。

升级和回退按[用户手册](user-guide.md#如何升级和回退)执行。公开发布前核对[已知问题](README.md#已知限制)，开始下一版前单独保存本版验证记录，保留历史附件和摘要。
