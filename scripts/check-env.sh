#!/bin/bash
# 检查开发环境。只报告变量名和检查结果，不将 .env 作为 Shell 脚本执行。
set -u
cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit 1

if [[ ! -f .env ]]; then
    echo '缺少 .env，请复制 .env.example 并填写配置。' >&2
    exit 1
fi

errors=0
for tool in go node npm docker; do
    if ! command -v "$tool" >/dev/null; then
        echo "$tool 未安装" >&2
        errors=1
    fi
done
if (( errors )); then exit 1; fi

if ! docker info >/dev/null 2>&1; then
    echo '无法连接 Docker 服务。' >&2
    errors=1
fi
if ! docker compose version >/dev/null 2>&1; then
    echo '需要 Docker Compose v2 或更高版本。' >&2
    errors=1
elif ! docker compose config --quiet >/dev/null 2>&1; then
    echo 'Compose 配置无效，请检查 .env 和 docker-compose.yml。' >&2
    errors=1
fi

export WEKBGO_CHECK_SERVICES="$(docker compose config --services 2>/dev/null)"
node --input-type=module <<'JS' || errors=1
import { readFileSync } from 'node:fs'
import { parseEnv } from 'node:util'

let env
try {
    env = parseEnv(readFileSync('.env', 'utf8'))
} catch {
    console.error('无法读取 .env，请检查权限及文件格式。')
    process.exit(1)
}
const fail = message => { console.error(message); process.exitCode = 1 }
function validAESKey(value) {
    if (Buffer.byteLength(value) === 32 || /^[0-9a-f]{64}$/i.test(value)) return true
    if (value.length !== 43 && value.length !== 44) return false
    const bytes = Buffer.from(value, 'base64')
    if (bytes.length !== 32) return false
    const standard = bytes.toString('base64')
    const url = bytes.toString('base64url')
    return [standard, standard.slice(0, -1), url, url + '='].includes(value)
}
const services = new Set(process.env.WEKBGO_CHECK_SERVICES.split(/\s+/))
function requireBundledService(name, address) {
    const host = address?.replace(/^\w+:\/\//, '').split(/[/:]/)[0]
    if (host === name && !services.has(name)) fail('请先启用 Compose 中的 ' + name + ' 服务或配置外部地址')
}
if (env.STORAGE_TYPE === 'minio') requireBundledService('minio', env.MINIO_ENDPOINT || 'minio:9000')
if (env.NEO4J_ENABLE?.toLowerCase() === 'true') requireBundledService('neo4j', env.NEO4J_URI || 'bolt://neo4j:7687')
const required = ['DB_DRIVER', 'JWT_SECRET', 'SYSTEM_AES_KEY', 'STORAGE_TYPE']
const primary = env.DB_DRIVER?.trim()
if (primary === 'postgres') {
    required.push('DB_HOST', 'DB_PORT', 'DB_USER', 'DB_PASSWORD', 'DB_NAME')
    const mode = env.DB_SSLMODE || 'disable'
    if (!['disable', 'require', 'verify-ca', 'verify-full'].includes(mode)) fail('DB_SSLMODE 无效')
    if (mode !== 'disable' && env.PGSSLROOTCERT) {
        const source = env.PGSSLROOTCERT === '/run/pg/ca.pem' ? './certs/root.crt' : env.PGSSLROOTCERT
        try { readFileSync(source) } catch { fail('请核对 PGSSLROOTCERT 及证书的宿主机挂载路径') }
    }
} else if (primary === 'sqlite') required.push('DB_PATH')
else fail('DB_DRIVER 仅支持 postgres 或 sqlite')
const storage = {
    local: ['LOCAL_STORAGE_BASE_DIR'], minio: ['MINIO_ENDPOINT','MINIO_BUCKET_NAME','MINIO_ACCESS_KEY_ID','MINIO_SECRET_ACCESS_KEY'],
    s3: ['S3_REGION','S3_BUCKET_NAME'], tos: ['TOS_ENDPOINT','TOS_REGION','TOS_ACCESS_KEY','TOS_SECRET_KEY','TOS_BUCKET_NAME'],
    cos: ['COS_BUCKET_NAME','COS_REGION'], oss: ['OSS_ENDPOINT','OSS_BUCKET_NAME'], obs: ['OBS_ENDPOINT','OBS_BUCKET_NAME'],
}
if (!Object.hasOwn(storage,env.STORAGE_TYPE)) fail('STORAGE_TYPE 无效')
else required.push(...storage[env.STORAGE_TYPE])
if (env.NEO4J_ENABLE?.toLowerCase() === 'true') required.push('NEO4J_URI','NEO4J_USERNAME','NEO4J_PASSWORD')
if (env.REDIS_ADDR?.trim() && !['', 'memory','redis'].includes(env.STREAM_MANAGER_TYPE || '')) fail('STREAM_MANAGER_TYPE 无效')
const engines = {
    postgres: [], sqlite: [], elasticsearch_v7: ['ELASTICSEARCH_ADDR'], elasticsearch_v8: ['ELASTICSEARCH_ADDR'],
    opensearch: ['OPENSEARCH_ADDR'], qdrant: ['QDRANT_HOST'], milvus: ['MILVUS_ADDRESS'],
    weaviate: ['WEAVIATE_HOST','WEAVIATE_GRPC_ADDRESS'], doris: ['DORIS_ADDR','DORIS_HTTP_PORT','DORIS_DATABASE','DORIS_USERNAME'],
    tencent_vectordb: ['TENCENT_VECTORDB_ADDR','TENCENT_VECTORDB_USERNAME','TENCENT_VECTORDB_API_KEY','TENCENT_VECTORDB_DATABASE'],
}
const drivers = new Set((env.RETRIEVE_DRIVER?.trim() || primary || '').split(',').map(d => d.trim()).filter(Boolean))
if (!drivers.size || drivers.has('elasticsearch_v7') && drivers.has('elasticsearch_v8')) fail('请检查 RETRIEVE_DRIVER 的组合')
for (const driver of drivers) {
    if (!Object.hasOwn(engines,driver)) fail('RETRIEVE_DRIVER 含不支持的引擎')
    else if (['sqlite','postgres'].includes(driver) && primary !== driver) fail('内置检索应与主库一致')
    else required.push(...engines[driver])
}
for (const key of new Set(required)) if (!env[key]?.trim()) fail(key + ' 未设置')
if (env.SYSTEM_AES_KEY && !validAESKey(env.SYSTEM_AES_KEY)) {
    console.error('SYSTEM_AES_KEY 需为 32 字节原文，或对应的 64 位十六进制、Base64 编码。')
    process.exitCode = 1
}
JS

if (( errors )); then exit 1; fi
echo '开发环境检查通过。'
echo '启动服务请执行 docker compose up -d --build。'
