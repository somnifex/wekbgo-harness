import test from 'node:test'
import assert from 'node:assert/strict'
import { createScopes } from '../lib/scope.js'

test('默认无库，按会话授权，撤销、移除与关闭使在途选择失效', () => {
  const rows = [{ root: '/a' }, { root: '/b' }]
  const scopes = createScopes(() => rows)
  const sessionId = 'A'
  const { libraries, ids } = scopes.selection({ sessionId })
  assert.deepEqual(ids, [])
  const [a,b] = libraries.map(row => row.id)
  assert.throws(() => scopes.selection({ sessionId, ids: ['/a'] }))
  scopes.selection({ sessionId, ids: [a,b] })
  assert.throws(() => scopes.resolve('B', 'kb_search'))
  assert.throws(() => scopes.resolve('A', 'kb_update'))
  const both = scopes.resolve('A', 'kb_search')
  const stale = scopes.selection({ sessionId, ids: [], expected: [a] })
  assert.equal(stale.conflict, true)
  assert.deepEqual(stale.ids, [a,b])
  scopes.selection({ sessionId, ids: [b,a] })
  assert.equal(both.signal.aborted, false)
  assert.equal(both.rows.length, 2)
  rows.pop()
  scopes.prune()
  assert.equal(both.signal.aborted, true)
  const single = scopes.resolve('A', 'kb_list')
  assert.equal(single.rows[0].id, a)
  scopes.selection({ sessionId, ids: [] })
  assert.equal(single.signal.aborted, true)
  assert.throws(() => scopes.resolve('A', 'kb_search'))
  scopes.selection({ sessionId, ids: [a] })
  const last = scopes.resolve('A', 'kb_read')
  scopes.close()
  assert.throws(() => scopes.selection({ sessionId, ids: [a] }), /停用/)
  assert.equal(last.signal.aborted, true)
})
