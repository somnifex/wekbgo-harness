// 只读检查已归档的分发附件和验证记录，不执行打包脚本。
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'

const root = join(import.meta.dirname, '..')
const read = file => readFileSync(join(root, file), 'utf8')
const { name, version } = JSON.parse(read('plugins/wekbgo-harness/package.json'))
const dir = join(root, 'dist', name, version)
const records = read('docs/harness/README.md').split(/\r?\n/)
const guide = name + '-user-guide-' + version
const files = [name + '-' + version + '.tgz', guide + '.html', guide + '.pdf']
const sums = readFileSync(join(dir, 'SHA256SUMS'), 'ascii').trimEnd().split(/\r?\n/)
assert.deepEqual(readdirSync(dir).sort(), [...files, 'SHA256SUMS'].sort(), '分发目录附件不符')
assert.equal(sums.length, files.length, '校验清单条数不符')
for (const file of files) {
  const bytes = readFileSync(join(dir, file))
  const sha = createHash('sha256').update(bytes).digest('hex')
  assert.ok(sums.includes(sha + '  ' + file), file + ' 与 SHA256SUMS 不一致')
  const row = ['|', file, '|', bytes.length, '|', sha, '|'].join(' ')
  assert.ok(records.includes(row), file + ' 与验证记录不一致')
  console.log(file, bytes.length, sha)
}
