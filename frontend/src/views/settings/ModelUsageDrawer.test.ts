import assert from 'node:assert/strict'
import test from 'node:test'
import { fixture, flush } from '../../test-utils/vueFixture.ts'

test('模型用量按币种展示，策略修订冲突保留草稿并阻止覆盖', async t => {
  const f = fixture(t)
  const updatePolicy = t.mock.fn(async (_: any) => { throw { $httpStatus: 409 } })
  const getPolicy = t.mock.fn(async () => ({ revision: 7, daily_calls: 100 }))
  const { vm } = f.component(new URL('./ModelUsageDrawer.vue', import.meta.url), {
    'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
    'tdesign-vue-next': { MessagePlugin: { error: assert.fail } },
    '@/api/model/governance': {
      getUsage: async () => ({ totals: [{ currency: 'USD' }, { currency: 'CNY' }] }),
      getPolicy, updatePolicy,
    },
  }, { models: [], visible: true })
  await flush()
  assert.equal(vm.rows.length, 2)
  vm.tab = 'policy'
  vm.switchTab()
  await flush()
  vm.draft.daily_calls = 123
  await vm.save()
  assert.equal(updatePolicy.mock.calls[0].arguments[0].revision, 7)
  assert.equal(vm.conflict, true)
  assert.equal(vm.draft.daily_calls, 123)
  await vm.save()
  assert.equal(updatePolicy.mock.callCount(), 1)
  assert.equal(getPolicy.mock.callCount(), 1)
})
