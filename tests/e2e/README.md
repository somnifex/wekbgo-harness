# 独立知识库端到端测试

仅在可丢弃的本机 Docker 环境运行。需要支持 !override 的 Docker Compose 2.24.4+、Node.js 22+ 和 Chrome。WSL 中在仓库根目录执行 Docker 命令；Node 和 Chrome 可在 Windows 侧使用同一工作区。应用请求经 127.0.0.1:28080 访问 Nginx。取消解析与 FAQ 并发测试通过 127.0.0.1:28082 暂停和放行模拟向量请求。测试不复用主部署的容器、数据库或密钥。确保端口 28080、28081、28082、28432 空闲，未设置生产数据库等同名环境变量。

## 运行范围

在仓库根目录执行 `node tests/e2e/compose-check.mjs`，先验证 10 种部署组合的 Compose 渲染。该命令不启动容器。

浏览器场景包含目录、标签、编辑、上传、预览、FAQ、渠道、治理、检索设置、微盘与 Wiki。视觉模型连接用例通过模拟渠道实际等待 45 秒的成功响应和服务端 60 秒超时，再检查按钮恢复与重试。接口场景另测文档检测、版本恢复、跨库检索、MCP 授权及并发更新。链接附件类型、首次标签删除冲突和 FAQ 首页和次页错误通过浏览器拦截模拟。Wiki 连续搜索和切页用例延后真实响应，核对旧页面不会覆盖新页面。详细环境与已执行范围见[验收记录](../../docs/weknora/verification.md)。

## 构建和启动

使用当前源码构建。DocReader 与令牌初始化容器共用同一个测试镜像。首次执行 init.mjs 创建随机环境文件，不会覆盖已有文件。默认测试使用 PostgreSQL、Redis 和本地文件，微盘使用合成的暂停数据源。Chrome 拦截凭据保存和远端资源列表，配置保存、重新打开与并发编辑冲突通过应用后端和测试库核对。另有独立的微盘同步测试记录，默认脚本不连接企业微盘。

```bash
npm ci --prefix tests/e2e
node tests/e2e/init.mjs
docker build -t wekbgo-e2e/app:candidate -f docker/Dockerfile.app .
docker build -t wekbgo-e2e/ui:candidate frontend
docker build -t wekbgo-e2e/mock:fixture tests/e2e/mock-model
docker build -t wekbgo-e2e/docreader:fixture -f docker/Dockerfile.docreader .
dc() {
  docker compose -p wekbgo-e2e --env-file tests/e2e/.env.e2e -f docker-compose.yml -f tests/e2e/compose.e2e.yml "$@"
}
E2E_ADMIN=admin@example.test dc up -d --no-build --wait
E2E_REGISTER=1 npm test --prefix tests/e2e -- models.spec.mjs
dc up -d --no-build --wait
npm test --prefix tests/e2e
```

首次注册后移除管理员引导变量。模拟用例使用独立随机渠道名，可重复执行。测试会创建数据，直到销毁隔离卷才清空。浏览器默认使用 Chrome，设置 E2E_BROWSER=chromium 可使用 Playwright 安装的 Chromium。

## 真实模型（可选）

只在隔离栈中配置已授权的 HTTPS 渠道和测试凭证。内网域名需将 E2E_MODEL_HOSTS 设置为精确域名的逗号分隔列表，再执行 dc up。不要关闭地址校验或将真实凭证写入仓库。用系统设置指定默认对话、向量、重排模型。独立重排服务使用以 /v1 结尾的 Base URL，先添加重排模型，再测试渠道。

```bash
E2E_LIVE=1 E2E_DIMENSION=4096 npm test --prefix tests/e2e
```

可用 E2E_EMBEDDING_ID 指向另一个已保存的向量模型，并相应调整 E2E_DIMENSION。用例上传两份合成文档，等待解析完成，验证引用保护、向量检索、混合检索和实际重排，再把首条结果提交给流式模型调试接口核对回答。调用会消耗模型额度；请勿开启 trace。该测试会尝试删除受知识库引用的模型，严禁指向生产服务。

## 隔离服务回归

从仓库根目录运行，需 Go、CGO 工具链、Node.js、Docker 及 `npm ci --prefix tests/e2e`。Windows 通过 WSL Debian 调用 Docker，Linux 直接调用 Docker。脚本使用回环地址上的动态端口，退出时回收自己启动的容器和临时数据。

```bash
node tests/e2e/postgres-tls.mjs
node tests/e2e/external-search.mjs
node tests/e2e/external-search.mjs --redis qdrant
node tests/e2e/external-search.mjs --recreate
# 在 Linux 或 WSL 内运行
node tests/e2e/lifecycle.mjs
```

第一条使用临时 CA 和 PostgreSQL 17 验证安装与运行连接。第二条串行启动 `elasticsearch_v7`、`elasticsearch_v8`、`opensearch`、`qdrant`、`weaviate`、`milvus`，可在命令后指定一个或多个名称。每个实例使用独立 SQLite、模拟向量模型和真实应用接口。第三条在 Qdrant 场景中启用独立 Redis，额外执行文档重解析、摘要与问题生成、问答导入和 CSV 取样，并核对队列活动。

第四条依次验证 Weaviate 和 Milvus。双库写入后保留卷和端口，删除容器并重建。应用保持运行，按原文档编号检索并验证删除隔离。可在 `--recreate` 后单独指定 `weaviate` 或 `milvus`。

第五条使用 Node.js 24 的 `node:sqlite`，需要 Linux 信号、Go 的 SQLite 构建环境与 Redis 7 测试镜像。它先用三个独立数据库和一个临时 Redis 核对共享限额与命名空间，再用同一 SQLite 文件启动五次，检查渠道凭据跨编码读取、慢上传、六个工作池、正常退出及第二次信号。随后在表格向量化期间分别强制结束单机和 Redis 模式的测试应用，重启后检查分块与任务计数。Redis 模式会把已退出进程的租约调整到过期，并暂停专用 Redis 容器验证入队失败，恢复后重新解析同一文档。仅使用自动生成的测试密钥和本地模拟渠道。

首次启动时管理员切换本机模拟解析服务，验证切换失败后保留原地址、成功审计仅一条，并修改、回读和重置解析并发上限。模型并发设为 0 后，两个知识库同时上传 PDF，测试通过本机模拟 PaddleOCR 端点统计实际并发，并核对每份文档的分块。

单机测试另在临时 SQLite 中注入损坏的文档元数据并检查接口投影。模拟模型暂停首次问题和摘要响应，分别在用户保存分块、重新解析完成后放行，核对原请求被拒绝且新内容和索引保持不变。摘要用例在放行前把待处理数设为 2。

已启动隔离测试应用和模拟模型时，可在本目录运行 `npx playwright test table.spec.mjs document.spec.mjs`。CSV 用例读取索引完成的表摘要和列说明，边界样本还会重新解析并检查旧分块已消失。

以下 Go 集成测试需要单独准备可丢弃的服务，未设置环境变量时会跳过。使用 `go test -tags sqlite_fts5 -count=1 -v` 加对应包路径和 `-run` 测试名。禁止连接业务实例。

| 测试 | 包 | 环境 |
| --- | --- | --- |
| TestUTCWorkflow | `./internal/application/repository` | SQLite 默认运行。`WEKBGO_SCHEMA_TEST_POSTGRES_DSN` 指向一次性 PostgreSQL 测试库以追加验证。 |
| TestBundledDocReaderReconnect | `./internal/infrastructure/docparser` | 独立网络内设置 `DOCREADER_REQUIRE_LIVE_TESTS=true` 和 `DOCREADER_TEST_ADDR=docreader:50051`，使用共享的只读 `DOCREADER_BUNDLED_TOKEN_FILE`，仅允许该测试服务名。 |
| TestLiveMarkdownImageBoundaries | `./docreader/client` | `DOCREADER_REQUIRE_LIVE_TESTS=true`，另配隔离服务的 `DOCREADER_TEST_ADDR` 和 `DOCREADER_TEST_TOKEN`。 |
| TestMinIOStorageIntegration | `./internal/application/service` | 变量前缀 `WEKBGO_TEST_MINIO_`。`ENDPOINT` 和 `PEER` 填两个不同的 `127.0.0.1:端口`，共用 `ACCESS` 与 `SECRET`。首个实例另配 `NEXT_ACCESS` 和 `NEXT_SECRET`，有权访问相同测试桶。 |
| TestQdrantCollectionIsolation | `./internal/application/repository/retriever/qdrant` | `WEKBGO_RETRIEVER_TEST_QDRANT_PORT` 指定本机 gRPC 端口。 |
| Integration | `./internal/application/repository/retriever/neo4j` | `WEKBGO_NEO4J_TEST_URI` 指向仅监听本机的临时 Bolt 服务，启用 APOC，关闭认证。 |

## 回退和清理

当前代码会初始化或升级数据库。对比旧版本时，分别从同一份测试备份恢复到两个独立项目，使用不同端口和卷。不要让旧程序写入已升级的库。测试 SQLite 时按[部署组合](../../docs/deployment.md#主库与部署组合)调整测试副本，同时移除覆盖文件中的 postgres 服务。

确认项目名为 wekbgo-e2e 后，仅对该项目执行 dc down -v。移除本地 tests/e2e/.env.e2e 后，下次初始化会生成全新凭证。
