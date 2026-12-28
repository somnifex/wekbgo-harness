import { createHash } from 'node:crypto'
import { existsSync, mkdtempSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { modelFiles } from './lib/model.js'

// Building the archive uses a local source directory when supplied. The installed plugin never downloads weights.
const base = 'https://huggingface.co/Xenova/bge-small-zh-v1.5/resolve/75c43b069aac4d136ba6bc1122f995fedcfd2781/'
const urls = {
  'model.onnx': base + 'onnx/model_quantized.onnx',
  'tokenizer.json': base + 'tokenizer.json',
  LICENSE: 'https://raw.githubusercontent.com/FlagOpen/FlagEmbedding/master/LICENSE',
}
const root = import.meta.dirname
const dest = join(root, 'model')
const source = existsSync(dest) ? dest : process.env.WEKBGO_BUILD_MODEL
const temp = mkdtempSync(join(root, '.model-'))
try {
  for (const [file, url] of Object.entries(urls)) {
    const data = source ? readFileSync(join(source, file)) : Buffer.from(await (await fetch(url, { signal: AbortSignal.timeout(120000) })).arrayBuffer())
    if (createHash('sha256').update(data).digest('hex') !== modelFiles[file]) throw new Error('模型文件校验失败 ' + file)
    writeFileSync(join(temp, file), data)
  }
  const manifest = JSON.stringify(modelFiles)
  writeFileSync(join(temp, 'manifest.json'), manifest)
  if (!existsSync(dest)) renameSync(temp, dest)
  else if (readFileSync(join(dest, 'manifest.json'), 'utf8') !== manifest) throw new Error('模型清单已更改')
} finally { rmSync(temp, { recursive: true, force: true }) }
