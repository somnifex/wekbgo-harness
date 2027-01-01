import { requestDefaults, validateRequestSettings } from './visionRequest.js'
import { mergeRecognition, recognitionFields } from './recognitionSettings.js'
import { checkLayout } from './worker.js'
import { modelFiles } from './model.js'
import { createHash, randomUUID } from 'node:crypto'
import { fileURLToPath } from 'node:url'
import { homedir } from 'node:os'
import { access, stat, constants, realpath, opendir, open, unlink, mkdtemp, rmdir } from 'node:fs/promises'
import { isAbsolute, join, normalize, dirname, relative, sep } from 'node:path'

export const defaults = {
  ...requestDefaults,
  configVersion: 1, listPageSize: 50, imageUnderstanding: false, root: '~/WeKnowledge', windowsCompatibility: false, parser: 'auto', keepImages: true, keepTables: true, parseAll: false,
  mineruLayout: 'auto', mineruMode: 'compatible', mineruUrl: '', mineruModel: 'MinerU-4.0', mineruCredential: '',
  mineruSkipTlsVerify: true,
  librariesInitialized: false,
  layoutUrl: '', layoutCredential: '', layoutModel: '',
  visionSelection: 'auto', recognitionScope: 'complex', recognitionQuality: 'balanced', offlineOcr: 'fallback',
  allowWholeDocument: false, splitDelivery: false,
  visionEdge: 2200, visionProvider: '', visionModel: '', reviewPreset: '',
  embeddingTokenizer: '', embeddingLimit: 8192, queryPrefix: '',
  embeddingProvider: 'local', embeddingPackage: '', embeddingDigest: '', queryExpansion: true, embeddingUrl: '', embeddingModel: '', embeddingCredential: '',
  rerank: false, rerankUrl: '', rerankModel: '', rerankCredential: '',
}

export const choices = {
  visionConnection: ['host','compatible'], visionThinking: ['off','low','follow'],
  visionThinkingFormat: ['enable_thinking','chat_template_kwargs','thinking','reasoning_effort','custom'],
  visionSelection: ['auto','current','fixed'], recognitionScope: ['scan','complex','all'],
  recognitionQuality: ['fast','balanced','precise','custom'], offlineOcr: ['off','prefer','fallback'],
  parser: ['smart','auto', 'local', 'mineru', 'vlm'],
  mineruLayout: ['auto', 'native', 'page', 'local', 'service', 'vision'],
  mineruMode: ['compatible', 'self', 'cloud', 'local'],
  embeddingProvider: ['local', 'bge', 'openai', 'ollama'],
}

export { recognitionFields }

export function configSchema(Schema) {
  // 按库比较登记标识和生效配置，避免收藏或置顶中止正在运行的任务。
  const fields = Object.fromEntries(Object.entries(defaults).map(([field, value]) => {
    const schema = choices[field] ? Schema.union(choices[field]) : Schema[typeof value]()
    return [field, schema.default(value).volatile()]
  }))
  fields.libraries = Schema.array(Schema.object({
    root: Schema.string().required(), name: Schema.string().required(), description: Schema.string(),
    registration: Schema.string(), smartDefault: Schema.boolean(), pageGrant: Schema.string(),
    recognition: Schema.object(Object.fromEntries(recognitionFields.map(k => [k, choices[k] ? Schema.union(choices[k]) : Schema[typeof defaults[k]]()]))),
    favorite: Schema.boolean(), pinned: Schema.boolean(), opened: Schema.number(),
  })).default([]).volatile()
  return Schema.object(fields)
}

const cloud = 'https://mineru.net/api/v4'
export function routeNames(config, method, args = {}) {
  if (method === 'kb_search' && args.mode === 'keyword') return []
  const endpoint = kind => {
    const address = new URL(config[kind + 'Url'])
    if (!['http:', 'https:'].includes(address.protocol) || address.username || address.password || address.search || address.hash) throw new Error('模型服务地址无效')
    if (kind === 'layout') return address.href
    return [address.origin, config[kind + 'Model']].filter(Boolean).join(' · ')
  }
  if (method === 'kb_inspect' && args.probe) {
    if (args.probe === 'embedding') return ['向量检测 · 两次样张 · ' + (['local','bge'].includes(config.embeddingProvider) ? '本地' : endpoint('embedding'))]
    if (config.parser !== 'mineru' || config.mineruMode !== 'compatible') throw new Error('请先配置 MinerU 兼容接口')
    const limit = { basic: 2, full: 5, table: 1, formula: 1, image: 1 }[args.probe]
    if (!limit) throw new Error('检测次数超出限制')
    return ['合成样张 · 最多 ' + limit + ' 次 · ' + endpoint('mineru')]
  }
  const targets = []
  const sync = ['kb_import', 'kb_reindex', 'kb_search', 'kb_save', 'kb_update'].includes(method)
  if (sync && ['openai', 'ollama'].includes(config.embeddingProvider)) targets.push((method === 'kb_search' ? '向量化查询 · ' : '向量化资料正文 · ') + endpoint('embedding'))
  if (method === 'kb_search' && config.rerank) targets.push('重排检索片段 · ' + endpoint('rerank'))
  if (method === 'kb_import' && args.path && !/[.](pdf|png|jpe?g|bmp|tiff?|webp|gif)$/i.test(args.path)) return targets
  if (method === 'kb_import' && config.parser === 'mineru' && config.mineruMode !== 'local') {
    if (config.mineruMode === 'compatible') {
      targets.push('文档页图 · ' + endpoint('mineru'))
      if (config.mineruLayout === 'service') targets.push('版面分析 · ' + endpoint('layout'))
      if (config.mineruLayout === 'vision') targets.push('版面分析 · ' + (config.visionModel || '当前视觉模型'))
    }
    else if (/[.]pdf$/i.test(args.path)) throw new Error('此接口要求 PDF 原件，请改用智能解析或 MinerU 图片兼容接口')
    else targets.push('上传图片 · ' + (config.mineruMode === 'cloud' ? cloud : endpoint('mineru')))
  }
  if (method === 'kb_import' && config.parser === 'vlm' && !config.splitDelivery) {
    targets.push('页图 · ' + (config.visionModel || '当前视觉模型'))
    if (config.reviewPreset) targets.push('原图与转录复核 · ' + config.reviewPreset)
  }
  return targets
}

export function libraryRoot(value) {
  const root = value.startsWith('~/') ? join(homedir(), value.slice(2)) : value
  if (!isAbsolute(root) || root.includes('\0')) throw new Error('请选择知识库目录')
  return normalize(root)
}

// 新目录可能尚未建立，先解析已存在的父目录，防止通过目录别名重复登记。
async function canonical(root) {
  let parent = root
  for (;;) {
    try { return join(await realpath(parent), relative(parent, root)) }
    catch (error) {
      if (error.code !== 'ENOENT' || parent === dirname(parent)) throw error
      parent = dirname(parent)
    }
  }
}

export async function checkOverlap(root, roots) {
  const path = await canonical(root)
  const inside = diff => !isAbsolute(diff) && diff !== '..' && !diff.startsWith('..' + sep)
  for (const other of roots) {
    const target = await canonical(libraryRoot(other))
    if (!relative(path, target)) return '该目录已登记为知识库'
    if (inside(relative(path, target)) || inside(relative(target, path))) return '知识库目录不能互相包含'
  }
}

// Windows 的 fs.access(W_OK) 不检查目录 ACL。用户确认后才用宿主身份试写。
async function probeDirectory(parent, existing) {
  const temp = await mkdtemp(join(parent, '.wekbgo-check-'))
  try {
    const path = join(existing ? parent : temp, '.wekbgo-check-' + randomUUID())
    const file = await open(path, 'wx', 0o600)
    try { await file.close() } finally { await unlink(path) }
  } finally { await rmdir(temp) }
}

export async function checkRoot(value, write = false) {
  const root = libraryRoot(value)
  let parent = root
  for (;;) {
    let info
    try {
      info = await stat(parent)
    } catch (error) {
      if (error.code !== 'ENOENT' || parent === dirname(parent)) throw error
      parent = dirname(parent)
      continue
    }
    if (!info.isDirectory()) throw new Error('请选择文件夹')
    if (process.platform === 'win32') {
      await (await opendir(parent)).close()
      if (write) await probeDirectory(parent, parent === root)
    } else await access(parent, constants.R_OK | constants.W_OK | constants.X_OK)
    return root
  }
}

// 保存前仅核对配置和宿主能力，不上传样张，不打开或更改资料库。
export async function validateSettings(host, config, patch, signal, row) {
  const global = { ...defaults, ...config }
  for (const [name, value] of Object.entries(patch)) {
    if (!Object.hasOwn(defaults, name) || typeof value !== typeof defaults[name]) throw new Error('设置项无效')
    global[name] = value
  }
  for (const [key, value] of Object.entries(row?.recognition || {})) {
    if (!recognitionFields.includes(key) || typeof value !== typeof defaults[key]) throw new Error('设置项无效')
  }
  const candidate = row ? mergeRecognition(global, row) : global
  if (![30, 50, 100].includes(candidate.listPageSize)) throw new Error('分页数量无效')
  const compatible = candidate.parser === 'mineru' && candidate.mineruMode === 'compatible'
  if (candidate.parser === 'mineru' && candidate.mineruMode === 'cloud' && !candidate.mineruCredential) throw new Error('找不到所选凭据')
  if (candidate.parser === 'smart' || candidate.parser === 'vlm' || compatible && candidate.mineruLayout === 'vision') {
    const { visionProvider, visionModel } = candidate
    if (candidate.visionConnection !== 'compatible' && candidate.visionSelection === 'fixed' && !visionProvider) throw new Error('请选择指定的视觉模型')
    if (candidate.visionConnection !== 'compatible' && !!visionProvider !== !!visionModel) throw new Error('请同时填写提供方和视觉模型')
    if (candidate.visionConnection !== 'compatible' && visionProvider) {
      const info = await host.llm?.resolveModelInfo(visionProvider, visionModel, signal)
      if (!info?.inputModalities?.includes('image')) throw new Error('请选择支持图片的模型')
    }
  }
  const env = await environment(host, candidate, true)
  if (env.WEKBGO_LAYOUT_MODEL) await checkLayout(env, signal)
  if (env.WEKBGO_LAYOUT_URL) return { url: env.WEKBGO_LAYOUT_URL, ref: candidate.layoutCredential, windowsCompatibility: candidate.windowsCompatibility }
}

export async function environment(ctx, config, checkOnly = false) {
  validateRequestSettings({ ...requestDefaults, ...config })
  if (config.visionCredential && checkOnly && !(await ctx.credentials?.describe(config.visionCredential))?.configured) throw new Error('找不到所选凭据')
  if (config.configVersion !== 1) throw new Error('配置版本不兼容')
  const env = {}
  if (config.windowsCompatibility === true) env.WEKBGO_WINDOWS_COMPATIBILITY = '1'
  for (const k of ['PATH','ProgramFiles','SYSTEMROOT','WINDIR','TMPDIR','TMP','TEMP','HOME','USERPROFILE','LOCALAPPDATA','APPDATA','LANG','TESSDATA_PREFIX','WEKBGO_PYTHON','WEKBGO_EMBEDDING_PYTHON','WEKBGO_SHEET_ROWS']) {
    if (process.env[k]) env[k] = process.env[k]
  }
  const root = libraryRoot(config.root)
  for (const [key, values] of Object.entries(choices)) if (!values.includes(config[key])) throw new Error('配置项无效')
  async function channel(kind) {
    const prefix = 'WEKBGO_' + kind.toUpperCase()
    const address = kind === 'mineru' && config.mineruMode === 'cloud' ? cloud : config[kind + 'Url']
    if (!URL.canParse(address)) throw new Error('模型服务地址无效')
    const url = new URL(address)
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.search || url.hash) throw new Error('模型服务地址无效')
    if (kind === 'layout' && url.protocol === 'http:' && !['localhost','127.0.0.1','[::1]'].includes(url.hostname)) throw new Error('布局服务需要 HTTPS 或本机地址')
    env[prefix + '_URL'] = kind === 'layout' ? url.href : url.href.replace(/\/$/, '')
    if (kind !== 'layout') env[prefix + '_MODEL'] = config[kind + 'Model']
    const ref = config[kind + 'Credential']
    if (!ref) return
    if (!/^[A-Za-z_][A-Za-z_0-9]*$/.test(ref)) throw new Error('凭据名称无效')
    if (checkOnly) {
      if (!(await ctx.credentials?.describe(ref))?.configured) throw new Error('找不到所选凭据')
      return
    }
    const value = (await ctx.credentials?.resolve(ref))?.value
    if (!value) throw new Error('找不到所选凭据')
    env[prefix + '_KEY'] = value
  }
  if (!env.WEKBGO_PYTHON && process.platform === 'win32' && env.LOCALAPPDATA) {
    const runtime = join(env.LOCALAPPDATA, 'WeKBGo-Harness', 'cp312')
    const python = join(runtime, 'Scripts', 'python.exe')
    if (await access(join(runtime, '.ready')).then(() => true, () => false)) {
      await access(python)
      env.WEKBGO_PYTHON = python
    }
  }
  if (process.platform === 'win32' && process.arch === 'x64') {
    const modules = fileURLToPath(new URL('../bin/reader/', import.meta.url))
    if (await access(join(modules, 'pypdf', '__init__.py')).then(() => true, () => false)) {
      env.WEKBGO_READER_LIB = modules
      const python = join(dirname(process.execPath), 'resources/runtime/primary-runtime/dependencies/python/python.exe')
      if (!env.WEKBGO_PYTHON && await access(python).then(() => true, () => false)) env.WEKBGO_PYTHON = python
    }
  }
  if (!Number.isSafeInteger(config.visionEdge) || config.visionEdge < 256 || config.visionEdge > 4096) throw new Error('分区边长须为 256 至 4096 像素')
  const limits = ctx.attachments?.imageLimits
  const edge = Math.min(config.visionEdge, limits?.maxImageDimension ?? Infinity, Math.floor(Math.sqrt(limits?.maxImagePixels ?? Infinity)))
  if (edge < 256 && ['smart','vlm'].includes(config.parser)) throw new Error('宿主图片尺寸上限过低')
  env.WEKBGO_VLM_MAX_EDGE = String(Math.max(256, edge))
  env.WEKBGO_ROOT = root
  env.WEKBGO_EMBEDDING_PROVIDER = config.embeddingProvider
  if (config.embeddingProvider === 'bge') {
    env.WEKBGO_EMBEDDING_PROVIDER = 'local'
    env.WEKBGO_EMBEDDING_PACKAGE = fileURLToPath(new URL('../model', import.meta.url))
    env.WEKBGO_EMBEDDING_MANIFEST_SHA256 = createHash('sha256').update(JSON.stringify(modelFiles)).digest('hex')
  } else if (config.embeddingProvider !== 'local') {
    await channel('embedding')
    if (config.embeddingTokenizer) {
      if (!isAbsolute(config.embeddingTokenizer) || !Number.isSafeInteger(config.embeddingLimit) || config.embeddingLimit < 8 || config.embeddingLimit > 1048576) throw new Error('请检查分词器路径与输入词元上限')
      await access(config.embeddingTokenizer, constants.R_OK)
      env.WEKBGO_EMBEDDING_TOKENIZER = config.embeddingTokenizer
      env.WEKBGO_EMBEDDING_TOKEN_LIMIT = String(config.embeddingLimit)
      env.WEKBGO_EMBEDDING_QUERY_PREFIX = config.queryPrefix
    }
  } else if (config.embeddingPackage) {
    env.WEKBGO_EMBEDDING_PACKAGE = config.embeddingPackage
    env.WEKBGO_EMBEDDING_MANIFEST_SHA256 = config.embeddingDigest.toLowerCase()
  }
  if (config.rerank) await channel('rerank')
  if (['smart','vlm'].includes(config.parser) && config.offlineOcr === 'off') env.WEKBGO_NATIVE_ONLY = 'true'
  env.WEKBGO_PARSER = ['smart','vlm'].includes(config.parser) ? 'local' : config.parser
  env.WEKBGO_FIGURES = String(config.parser === 'smart' && !!config.imageUnderstanding)
  env.WEKBGO_KEEP_IMAGES = String(config.keepImages !== false || env.WEKBGO_FIGURES === 'true')
  env.WEKBGO_KEEP_TABLES = String(config.keepTables !== false)
  env.WEKBGO_PARSE_ALL = String(config.parseAll)
  if (config.parser === 'mineru') {
    env.WEKBGO_MINERU_MODE = config.mineruMode
    if (process.env.SSRF_DNS_WHITELIST_ONLY) env.SSRF_DNS_WHITELIST_ONLY = process.env.SSRF_DNS_WHITELIST_ONLY
    if (config.mineruMode === 'local' && isAbsolute(process.env.MINERU_MODEL_BASE_DIR || '')) env.MINERU_MODEL_BASE_DIR = process.env.MINERU_MODEL_BASE_DIR
    if (config.mineruMode === 'compatible') {
      env.WEKBGO_MINERU_LAYOUT = config.mineruLayout
      if (config.mineruLayout === 'service') await channel('layout')
      if (config.mineruLayout === 'local') {
        if (!isAbsolute(config.layoutModel) || !/\.onnx$/i.test(config.layoutModel)) throw new Error('请选择本地布局模型')
        const info = await stat(config.layoutModel).catch(() => null)
        if (!info?.isFile() || !info.size) throw new Error('找不到本地布局模型')
        await access(config.layoutModel, constants.R_OK)
        env.WEKBGO_LAYOUT_MODEL = config.layoutModel
      }
    }
    if (config.mineruMode !== 'local') {
      await channel('mineru')
      const url = new URL(env.WEKBGO_MINERU_URL)
      const host = url.hostname.replace(/^\[|\]$/g, '').toLowerCase()
      const strict = !/^(?:0|f|false)?$/i.test(process.env.SSRF_DNS_WHITELIST_ONLY?.trim() || '')
      const allowed = [process.env.SSRF_WHITELIST, process.env.SSRF_WHITELIST_EXTRA]
        .some(list => list?.split(',').some(item => item.trim().toLowerCase() === host))
      const custom = ['compatible', 'self'].includes(config.mineruMode)
      // 仅授权用户明确填写的单一主机，宿主启用白名单模式时沿用精确授权。
      if (!/^[a-z0-9._:-]+$/.test(host)) throw new Error('模型服务地址无效')
      if (allowed || custom && !strict) env.SSRF_WHITELIST = host
      if (custom && url.protocol === 'https:') env.WEKBGO_MINERU_INSECURE_TLS = String(config.mineruSkipTlsVerify === true)
      env.WEKBGO_ALLOW_REMOTE_PARSE = 'true'
    }
  }
  return env
}
