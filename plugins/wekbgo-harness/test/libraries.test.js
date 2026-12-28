import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, mkdir, writeFile, readFile, rm, symlink, stat } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { catalog, removeLibrary } from '../lib/libraries.js'
import { managementRoute } from '../lib/management.js'

test('移除默认库切换到剩余库，移除最后一个库后保持空名录', async () => {
  const root = join(tmpdir(), '甲')
  const rows = catalog({ root, libraries: [{ name: '乙', root: join(tmpdir(), '乙') }] })
  const changes = []
  const remove = rows => removeLibrary({ row: rows[0], rows, root: rows[0].root, release() {}, update: (...args) => changes.push(args) })
  await remove(rows)
  assert.deepEqual(changes[0], [[rows[1]],rows[1].root])
  await remove(changes[0][0])
  assert.deepEqual(catalog({ root, libraries: changes[1][0], librariesInitialized: true }), [])
})

test('删除操作绑定管理实例、库目录和确认名称，不启动原生程序', async () => {
  const row = { root: join(tmpdir(), '甲库'), name: '甲库' }
  const calls = []
  const route = managementRoute(row, () => { throw new Error('无需打开目录') }, undefined, {
    libraries: [row], deleteLibrary: (...params) => calls.push(params),
  })
  const send = async (op, args, session) => (await route.fetch(new Request('http://localhost' + route.path, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ op, args, session }),
  }))).json()
  const { instance } = await send('librarySession')
  const args = { root: row.root, confirmName: row.name, revision: 1 }
  assert.ok((await send('deleteLibrary', args, 'old')).error)
  assert.ok((await send('removeLibrary', { ...args, root: 'other' }, instance)).error)
  assert.ok((await send('deleteLibrary', { ...args, confirmName: '乙库' }, instance)).error)
  assert.deepEqual(calls, [])
  assert.ok((await send('deleteLibrary', args, instance)).ok)
  assert.deepEqual(calls, [[row,true,1]])
})

test('永久删除保护目录与链接，名录写入冲突能还原，移除登记完整保留文件', async t => {
  const dir = await mkdtemp(join(tmpdir(), 'wekbgo-libraries-'))
  t.after(() => rm(dir, { recursive: true, force: true }))
  const row = { root: join(dir, '测试库'), name: '测试库' }
  const file = join(row.root, '笔记.txt')
  await mkdir(row.root)
  await writeFile(file, '原文')
  const params = { row, rows: [row], root: row.root, permanent: true, release() {}, update() {} }
  await assert.rejects(removeLibrary(params), /知识库数据/)
  await mkdir(join(row.root, '.wekbgo'))
  await assert.rejects(removeLibrary({ ...params, profile: row.root }), /受保护/)
  const linked = { root: join(dir, 'link') }
  await symlink(row.root, linked.root, 'junction')
  await assert.rejects(removeLibrary({ ...params, row: linked, rows: [linked] }), /目录无效/)
  await assert.rejects(removeLibrary({ ...params, update() { throw new Error('版本冲突') } }), /版本冲突/)
  await removeLibrary({ ...params, permanent: false })
  assert.equal(await readFile(file, 'utf8'), '原文')
  await removeLibrary(params)
  await assert.rejects(stat(row.root), { code: 'ENOENT' })
})
