import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { runInNewContext } from 'node:vm'
import { defaults } from '../lib/config.js'

test('配置页按模式展示字段，保留草稿并检查修改版本', async () => {
  let entry, render, i = 0
  const state = []
  const react = {
    useEffect() {},
    useRef: () => ({}),
    createElement: (type, props, ...children) => ({ type, props, children }),
    useState(initial) {
      const slot = i++
      if (!(slot in state)) state[slot] = initial
      return [state[slot], next => { state[slot] = typeof next === 'function' ? next(state[slot]) : next }]
    },
  }
  runInNewContext(readFileSync(new URL('../lib/client.js', import.meta.url), 'utf8'), {
    window: { __ModuleLoader__: { load: value => { entry = value } }, confirm: () => true },
  })
  assert.equal(entry.id, 'wekbgo-harness')
  const slots = new Map()
  entry.factory(() => react).apply({ slots: {
    inject: (_, cb) => cb(),
    register(meta, cb) {
      slots.set(meta.name, meta)
      if (meta.name === 'plugins.row.config') {
        assert.equal(meta.key, 'wekbgo-harness#wekbgo-harness')
        render = cb
      }
    },
  } })
  assert.equal(slots.get('sidebar.panellist').id, slots.get('main').key)
  assert.equal(slots.get('conversation.input.left').inject('chat-A').sessionId, 'chat-A')
  const form = {
    state: { value: defaults, status: 'ready', revision: 2, writable: true },
    async mutate(ops, revision) {
      assert.equal(revision, 2)
      assert.equal(ops[0].value, 'mineru')
      return false
    },
  }
  const page = render({ view: 'page', form })
  function draw() { i = 0; return page.type(page.props) }
  function find(node, name) {
    if (node?.props?.name === name) return node
    for (const child of node?.children || []) { const hit = find(child, name); if (hit) return hit }
  }
  assert.ok(!find(draw(), 'mineruUrl'))
  find(draw(), 'parser').props.onChange({ target: { value: 'mineru' } })
  assert.ok(find(draw(), 'mineruUrl'))
  await draw().props.onSubmit({ preventDefault() {} })
  assert.ok(JSON.stringify(draw()).includes('HTTPS'))
  find(draw(), 'mineruUrl').props.onChange({ target: { value: 'https://example.org/v1' } })
  form.state.revision = 3
  await draw().props.onSubmit({ preventDefault() {} })
  assert.ok(JSON.stringify(draw()).includes('未保存'))
})
