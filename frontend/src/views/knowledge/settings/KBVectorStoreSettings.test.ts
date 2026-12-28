import assert from 'node:assert/strict'
import test from 'node:test'
import { reactive } from 'vue'
import { fixture, flush } from '../../../test-utils/vueFixture.ts'

test('普通用户只能选择已有向量存储，管理员返回后刷新选项，编辑时不可更换', async t => {
  const f = fixture(t)
  const auth = reactive({ isSystemAdmin: false })
  const ui = reactive({ showSettingsModal: false, openSettings: t.mock.fn() })
  const values: string[] = []
  const data = [{ id: 'default', source: 'env' }, { id: 'one', source: 'user' }]
  const listVectorStores = t.mock.fn(async () => ({ success: true, data: [...data] }))
  const mount = (mode: string) => f.component(new URL('./KBVectorStoreSettings.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    'lucide-vue-next': {},
    '@/stores/auth': { useAuthStore: () => auth },
    '@/stores/ui': { useUIStore: () => ui },
    '@/api/vector-store': { listVectorStores },
  }, { mode, vectorStoreId: 'one', 'onUpdate:vectorStoreId': (id: string) => values.push(id) }).vm
  const vm = mount('create')
  await flush()
  assert.equal(vm.userStores.length, 1)
  assert.equal(vm.compatible({ available: false }), false)
  assert.equal(vm.compatible({ available: true }), true)
  vm.handleChange('missing')
  vm.handleChange('one')
  vm.goToVectorStoreSettings()
  assert.equal(ui.openSettings.mock.callCount(), 0)
  auth.isSystemAdmin = true
  vm.goToVectorStoreSettings()
  assert.equal(ui.openSettings.mock.callCount(), 1)
  ui.showSettingsModal = true
  await flush()
  data.push({ id: 'two', source: 'user' })
  ui.showSettingsModal = false
  await flush()
  assert.equal(vm.localVectorStoreId, 'one')
  assert.equal(vm.userStores.length, 2)
  mount('edit').handleChange('two')
  assert.equal(listVectorStores.mock.callCount(), 2)
  assert.deepEqual(values, ['one'])
})
