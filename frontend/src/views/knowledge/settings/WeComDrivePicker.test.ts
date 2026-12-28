import assert from 'node:assert/strict'
import test from 'node:test'
import { fixture, flush } from '../../../test-utils/vueFixture.ts'

test('微盘切换目录忽略旧响应，空页继续，跨页去重和勾选独立', async t => {
  const f = fixture(t)
  let resolveRoot!: (value: any) => void
  const root = new Promise(resolve => { resolveRoot = resolve })
  const file = { external_id: 'doc:file', name: 'A' }
  const folder = { external_id: 'folder:a', name: 'Dir', has_children: true }
  const listResourcePage = t.mock.fn(async (_: string, parent: string, cursor: string) => {
    if (!parent) return root
    if (!cursor) return { resources: [], next_cursor: 'next' }
    if (cursor === 'next') return { resources: [file], next_cursor: 'end' }
    return { resources: [file, { external_id: 'doc:b', name: 'B' }] }
  })
  const { vm } = f.component(new URL('./WeComDrivePicker.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    '@/api/datasource': { listResourcePage },
  }, { id: 'source', revision: 'v1', modelValue: [], names: {} })
  t.mock.timers.tick(1)
  vm.open(folder)
  await flush()
  t.mock.timers.tick(1)
  await flush()
  assert.equal(vm.rows.length, 1)
  vm.toggle(file)
  vm.toggle(folder)
  await vm.load(vm.generation)
  resolveRoot({ resources: [folder] })
  await flush()
  assert.equal(vm.rows.length, 2)
  assert.equal(vm.rows[0].name, 'A')
  assert.equal(vm.names['doc:file'].name, 'A')
  assert.equal(vm.ids.length, 2)
  vm.remove(file.external_id)
  assert.equal(vm.ids[0], folder.external_id)
})
