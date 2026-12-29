// DSH 通过模块加载器注入单个脚本。各组件沿用宿主提供的 React 和主题。
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
const root = import.meta.dirname
const source = name => readFileSync(join(root, 'ui', name + '.js'), 'utf8')
const shared = readFileSync(join(root, 'lib/recognitionSettings.js'), 'utf8').replace(/^export /gm, '')
const client = source('entry').replace('// @shared', () => shared).replace(/^[/][/] @include ([a-z]+)$/gm, (_, name) => source(name))
mkdirSync(join(root, 'bin'), { recursive: true })
writeFileSync(join(root, 'bin/client.js'), client)
