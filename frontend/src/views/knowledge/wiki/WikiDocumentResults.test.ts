import assert from 'node:assert/strict'
import test from 'node:test'
import { fixture, flush } from '../../../test-utils/vueFixture.ts'

for (const canEdit of [true, false]) {
  test('Wiki document results respect permissions and missing token reports, canEdit=' + canEdit, async t => {
    let retries = 0
    const f = fixture(t)
    const { vm } = f.component(new URL('./WikiDocumentResults.vue', import.meta.url), {
      'vue-i18n': { useI18n: () => ({ t: (key: string) => key }) },
      'tdesign-vue-next': { MessagePlugin: { success() {}, error() {} } },
      '@/api/wiki': {
        listWikiDocuments: async () => ({ data: { documents: [{
          can_retry: true, knowledge_id: 'd1', model_calls: 2, reported_calls: 1, tokens: 51,
        }], total: 1 } }),
        retryWikiDocuments: async () => { ++retries; return { data: { requeued: 1 } } },
      },
    }, { kbId: 'kb-a', canEdit })
    await flush()
    const doc = vm.documents[0]
    assert.equal(vm.tokens(doc), '—')
    assert.equal(vm.tokens({ ...doc, reported_calls: 2 }), '51')
    assert.equal(vm.reason('https://internal.invalid/'), 'common.operationFailed')
    await vm.retry(doc)
    assert.equal(retries, Number(canEdit))
  })
}
