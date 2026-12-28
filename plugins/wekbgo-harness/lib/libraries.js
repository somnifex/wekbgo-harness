import { randomUUID } from 'node:crypto'
import { lstat, realpath, rename, rm } from 'node:fs/promises'
import { homedir } from 'node:os'
import { basename, dirname, isAbsolute, join, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { checkOverlap, libraryRoot } from './config.js'

export const rootKey = root => {
  const path = resolve(libraryRoot(root))
  return process.platform === 'win32' ? path.toLowerCase() : path
}

export function catalog({ libraries = [], root, librariesInitialized }) {
  if (librariesInitialized || libraries.some(row => rootKey(row.root) === rootKey(root))) return libraries
  return [{ root, name: basename(root) }, ...libraries]
}

function contains(parent, child) {
  const diff = relative(parent, child)
  return !isAbsolute(diff) && diff !== '..' && !diff.startsWith('..' + sep)
}

async function checkTarget(root, others, profile) {
  const target = resolve(libraryRoot(root))
  const plugin = fileURLToPath(new URL('../', import.meta.url))
  const parent = dirname(target)
  const home = homedir()
  const protectedRoots = [home, process.cwd(), plugin, profile, ...['Desktop','Documents','Downloads','Pictures','Music','Videos'].map(name => join(home, name))].filter(Boolean)
  const system = process.platform === 'win32' ? [process.env.SystemRoot, process.env.ProgramFiles, process.env['ProgramFiles(x86)'], process.env.ProgramData] : ['/usr','/etc','/bin','/sbin','/lib','/System','/Applications','/proc','/dev','/sys']
  if (parent === target || protectedRoots.some(path => contains(target, path)) ||
      [...system, plugin, profile].some(path => path && contains(path, target))) throw new Error('该目录受保护，无法永久删除')
  const actual = await realpath(target)
  const info = await lstat(target)
  if (!info.isDirectory() || info.isSymbolicLink() || relative(actual, target) || info.dev !== (await lstat(parent)).dev ||
      await checkOverlap(target, others)) throw new Error('知识库目录无效或与其他库重叠')
  const marker = await lstat(join(target, '.wekbgo')).catch(() => null)
  if (!marker?.isDirectory() || marker.isSymbolicLink()) throw new Error('未找到知识库数据，请先打开该库或仅移除登记')
  return target
}

// 先将已核验的目录移到同级临时路径；名录发生冲突时可原样恢复。
export async function removeLibrary({ row, rows, root, profile, permanent, release, update }) {
  const remaining = rows.filter(item => item.root !== row.root)
  const nextRoot = rootKey(root) === rootKey(row.root) ? remaining[0]?.root : root
  const target = permanent && await checkTarget(row.root, remaining.map(item => item.root), profile)
  await release()
  if (!permanent) return update(remaining, nextRoot)
  const staged = join(dirname(target), '.wekbgo-delete-' + randomUUID())
  await rename(target, staged)
  let changed = false
  try {
    await update(remaining, nextRoot)
    changed = true
    await rm(staged, { recursive: true, maxRetries: 3 })
  } catch (error) {
    await rename(staged, target)
    if (changed) await update(rows, root)
    throw error
  }
}
