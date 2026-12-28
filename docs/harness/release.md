# WeKBGo-Harness 发布指南

[项目首页](../../README.md) · [更新日志](../../CHANGELOG.md) · [贡献指南](../../CONTRIBUTING.md) · [验证记录](README.md)

## 版本与附件

插件版本取自 [package.json](../../plugins/wekbgo-harness/package.json)。仓库根目录的 `VERSION`、前端版本和 Swagger 契约属于独立服务端。插件发布时单独维护插件版本及对应的安装示例。

当前候选版本为 **0.1.0**，验证平台为 Windows x64，宿主为 DeepSeek Harness 0.4.0-rc.1。以下文件位于 `plugins/wekbgo-harness/`，通过发行页附件分发，不纳入 Git。

| 附件 | 内容 |
| --- | --- |
| `wekbgo-harness-0.1.0.tgz` | DSH 插件、原生程序、两份技能、中文 BGE 模型及许可 |
| `wekbgo-components-win-x64-cp312.zip` | 可选的文档、OCR、向量依赖，适用于 DSH 桌面版 CPython 3.12 |
| `SHA256SUMS` | 同次发布的附件摘要，文件名与下载件一致 |

## 构建与验证

1. 从待发布源码开始，按[插件开发](../../CONTRIBUTING.md#插件开发)运行 Go 与 Node 测试。确认发布版本、目标架构、DSH 兼容范围及[变更说明](../../CHANGELOG.md)。
2. 在仓库根目录打开 PowerShell，运行以下命令。`npm pack` 在当前系统上编译原生程序，并将模型及许可复制到插件目录。已有同名归档时应先保留已发布版本。

~~~powershell
Set-Location plugins/wekbgo-harness
npm pack
node test/install-smoke.mjs
~~~

3. 安装测试会使用独立 DSH 配置。具备 Chrome 和 playwright-core 时，运行 `node test/install-smoke.mjs --web`，核对导入、取消、检索、重建及换库。资源和解析专项测试见[复现命令](README.md#复现)。
4. 如需分发组件，按[离线组件说明](../../plugins/wekbgo-harness/components/README.md#生成离线包)下载锁定依赖。压缩包顶层应直接包含 `install.cmd`、`install.py`、`README.md`、三个依赖清单与 `wheels/`。在隔离环境离线安装并检查各组功能。
5. 用 `tar -tf` 检查主包，核对原生程序摘要、模型清单、许可和技能。用 `tar -tf` 查看组件目录结构，逐项核对 wheel 与依赖清单中的 SHA-256。排除配置、原件、测试目录、日志及凭据。

## 许可与校验

- 主包保留 [MITNC-1.0](../../LICENSE)、[WeKnora 许可及第三方声明](../../LICENSE-WeKnora) 和模型许可。MITNC-1.0 包含特定主体和用途限制。
- 组件包包含 PyMuPDF 1.28.2，分发前需核对 AGPL 义务或商业授权，以及其他依赖的分发条件。若仅发布主包，校验清单只列主包，并同步调整下载说明。

确认最终附件后，在插件目录运行以下命令。文件内容或文件名变动后需重新校验，并同步[验证记录](README.md#交付范围)中的字节数和摘要。

~~~powershell
$pkg = Get-Content -Raw package.json | ConvertFrom-Json
$files = @("$($pkg.name)-$($pkg.version).tgz", 'wekbgo-components-win-x64-cp312.zip')
$lines = foreach ($file in $files) {
    $hash = Get-FileHash -LiteralPath $file -Algorithm SHA256 -ErrorAction Stop
    "$($hash.Hash.ToLowerInvariant())  $file"
}
[IO.File]::WriteAllText((Join-Path $PWD 'SHA256SUMS'), ($lines -join "`n") + "`n", [Text.Encoding]::ASCII)
~~~

## 发布与回退

核对 `git status --short --untracked-files=all` 与 `git diff --check`，特别检查新增源码、技能、安装脚本及测试是否齐全。记录实际验证的版本、已知限制和未测试的外部服务。发布时以对应源码版本和已验证附件为准，保留历史版本的下载件与摘要。

升级前停用插件，备份整个知识库和 DSH 配置。需要回退时停用当前插件，在独立目录恢复备份并用原版本核对笔记、原件和索引。只变更过向量模型时，可参照[索引回退](../../plugins/wekbgo-harness/README.md#向量检索)恢复上一代检索配置。
