# WeKBGo-Harness 离线组件

适用于 Windows x64 和 DeepSeek Harness 桌面版自带的 CPython 3.12。解压整个压缩包，在解压目录运行 install.cmd，完成后重启 DSH。安装不联网，不改变系统 Python。若 DSH 不在默认目录，可用其 python.exe 执行 install.py。

默认包含三组组件。仅需部分组件时，可在解压目录的 PowerShell 运行以下命令。扫描识别和语义检索可以按需追加。

~~~powershell
.\install.cmd --groups documents
.\install.cmd --groups ocr
.\install.cmd --groups vectors
~~~

- documents 包含 PDF、图片、Word、Excel 和 PowerPoint 读取所需的库。
- ocr 包含 RapidOCR 和 ONNX 依赖，处理扫描 PDF 时还需 documents。
- vectors 用于插件内置的 BGE 模型。安装后在混合检索中选择本地语义检索并重建索引。

默认安装在用户的 LocalAppData 下 WeKBGo-Harness\cp312。显式设置的 WEKBGO_PYTHON 优先。使用 --target 指定其他目录时，请将该变量指向目标目录内的 Scripts\python.exe。旧版 Office 转换依赖单独安装的 LibreOffice。本地 MinerU 程序和布局权重需要另行准备。

## 生成离线包

在包含三个依赖清单的目录运行 install.cmd --download。该操作联网下载锁定版本，并根据清单核对 SHA-256。将 wheels 文件夹、三个清单、安装脚本和本说明一起归档。依赖的授权条款随每个 wheel 分发。重新分发前请核对各项目许可，特别是 PyMuPDF 的 AGPL 或商业许可。
