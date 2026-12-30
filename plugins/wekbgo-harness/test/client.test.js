import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { runInNewContext } from 'node:vm'
import { defaults } from '../lib/config.js'
import { managementRoute } from '../lib/management.js'

function find(node, match) {
  if (!node || typeof node !== 'object') return
  if (match(node)) return node
  for (const child of (Array.isArray(node) ? node : node.children || [])) {
    const hit = find(child, match)
    if (hit) return hit
  }
}
const text = node => typeof node === 'string' ? node : (Array.isArray(node) ? node : node?.children || []).map(text).join('')
const input = (node, name) => find(node, item => item.props?.name === name)
const response = data => ({ ok: true, json: async () => structuredClone(data) })

function clientHarness({ fetch = async () => response({ ok: true }) } = {}) {
  let entry, active
  const slots = new Map()
  const react = {
    Component: class {},
    createElement: (type, props, ...children) => ({ type, props: props || {}, children }),
    useState(initial) {
      const { hooks } = active, slot = active.index++
      if (!(slot in hooks)) hooks[slot] = typeof initial === 'function' ? initial() : initial
      return [hooks[slot], next => { hooks[slot] = typeof next === 'function' ? next(hooks[slot]) : next }]
    },
    useRef(initial) { return react.useState(() => ({ current: initial }))[0] },
    useEffect(effect, deps) {
      const instance = active, slot = instance.index++
      const previous = instance.hooks[slot]
      if (previous && deps?.every((value, i) => Object.is(value, previous.deps[i]))) return
      instance.effects.push(() => { previous?.cleanup?.(); instance.hooks[slot] = { deps, cleanup: effect() } })
    },
  }
  runInNewContext(readFileSync(new URL('../bin/client.js', import.meta.url), 'utf8'), {
    window: { __ModuleLoader__: { load: value => { entry = value } }, confirm: () => true },
    fetch, AbortController, AbortSignal,
  })
  entry.factory(() => react).apply({ slots: { inject: (_, cb) => cb(), register: (meta, render) => slots.set(meta.name, render) } })
  const mount = element => {
    const instance = { hooks: [], effects: [], index: 0 }
    return {
      draw(props = element.props) {
        active = instance; instance.index = 0
        const tree = element.type(props)
        for (const effect of instance.effects.splice(0)) effect()
        return tree
      },
      close() { for (const hook of instance.hooks) hook?.cleanup?.() },
    }
  }
  const settings = form => mount(slots.get('plugins.row.config')({ view: 'page', form }))
  return { settings }
}
test('Windows 运行时兼容默认未选并沿用草稿提交', async () => {
  let submitted
  const form = {
    state: { value: { ...defaults }, status: 'ready', revision: 3, writable: true },
    async mutate(ops, revision) { submitted = { ops, revision }; return true },
  }
  const requests = []
  const harness = clientHarness({ fetch: async (_, options) => {
    requests.push(JSON.parse(options.body)); return response({ ok: true })
  } })
  const page = harness.settings(form)
  page.draw()
  assert.equal(input(page.draw(), 'windowsCompatibility').props.type, 'checkbox')
  assert.equal(input(page.draw(), 'windowsCompatibility').props.checked, false)
  input(page.draw(), 'windowsCompatibility').props.onChange({ target: { checked: true } })
  assert.equal(input(page.draw(), 'windowsCompatibility').props.checked, true)
  await page.draw().props.onSubmit({ preventDefault() {} })
  assert.equal(requests.find(row => row.op === 'validateSettings').args.windowsCompatibility, true)
  assert.deepEqual(JSON.parse(JSON.stringify(submitted)), { ops: [{ op: 'set', path: ['windowsCompatibility'], value: true }], revision: 3 })
  assert.ok(text(page.draw()).includes('已保存'))
  page.close()
})

test('旧库在基本信息保存兼容模式和恢复解析继承时不提交已移除的用量上限', async () => {
  const recognition = { recognitionQuality:'precise', visionEdge:3072, recognitionScope:'complex', keepImages:false }
  const row = { root:'~/示例', name:'示例', registration:'id', pageGrant:'grant',
    recognition:{ ...recognition, parseBudget:128, outputBudget:524288 } }
  const value = { ...defaults, root:row.root, parser:'smart', libraries:[row] }
  const route = managementRoute(value, assert.fail, undefined, { libraries:value.libraries })
  const form = { state:{ value, revision:1, status:'ready', writable:true }, async mutate(ops) {
    for (const op of ops) value[op.path[0]] = op.value
    this.state.revision++
    return true
  } }
  const page = clientHarness({ fetch: (url, options) => route.fetch(new Request('http://localhost' + url, options)) }).settings(form)
  const save = () => page.draw().props.onSubmit({ preventDefault() {} })
  find(page.draw(), item => item.type === 'select' && !item.props.name).props.onChange({ target:{value:row.root} })
  input(page.draw(), 'windowsCompatibility').props.onChange({ target:{checked:true} })
  await save()
  assert.equal(text(find(page.draw(), item => item.props?.role === 'status')), '已保存')
  assert.equal(value.windowsCompatibility, true)
  assert.equal(value.libraries[0], row)
  input(page.draw(), 'keepTables').props.onChange({ target:{checked:false} })
  await save()
  assert.deepEqual({ ...value.libraries[0].recognition }, { ...recognition, keepTables:false })
  assert.equal(value.libraries[0].pageGrant, 'grant')
  find(page.draw(), item => item.type === 'button' && text(item) === '全部恢复继承').props.onClick()
  await save()
  assert.equal(value.libraries[0].recognition, undefined)
  page.close()
})

test('配置页按模式展示字段，保留草稿并检查修改版本', async () => {
  let entry, render, i = 0
  const state = []
  const react = {
    Component: class {},
    useEffect() {},
    useRef: current => ({ current }),
    createElement: (type, props, ...children) => ({ type, props, children }),
    useState(initial) {
      const slot = i++
      if (!(slot in state)) state[slot] = initial
      return [state[slot], next => { state[slot] = typeof next === 'function' ? next(state[slot]) : next }]
    },
  }
  runInNewContext(readFileSync(new URL('../bin/client.js', import.meta.url), 'utf8'), {
    window: { __ModuleLoader__: { load: value => { entry = value } }, confirm: () => true },
    AbortController, AbortSignal,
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
  const example = name => find(draw(), name).props.placeholder
  const change = (name, value) => find(draw(), name).props.onChange({ target: { value } })
  assert.equal(example('mineruUrl'), 'https://mineru.example.com/v1')
  change('mineruMode', 'self')
  assert.equal(example('mineruUrl'), 'http://127.0.0.1:8000')
  change('mineruMode', 'compatible')
  change('mineruLayout', 'service')
  assert.equal(example('layoutUrl'), 'https://layout.example.com/predict')
  change('mineruLayout', 'local')
  assert.ok(example('layoutModel').endsWith('.onnx'))
  assert.ok(example('root').includes('~/WeKnowledge'))
  assert.ok(example('embeddingPackage').includes('Models'))
  change('embeddingProvider', 'openai')
  assert.equal(example('embeddingUrl'), 'https://api.openai.com/v1')
  assert.ok(example('embeddingTokenizer').endsWith('tokenizer.json'))
  change('embeddingProvider', 'ollama')
  assert.equal(example('embeddingUrl'), 'http://127.0.0.1:11434')
  assert.equal(find(draw(), 'embeddingUrl').props.value, '')
  find(draw(), 'rerank').props.onChange({ target: { checked: true } })
  assert.equal(example('rerankUrl'), 'https://api.example.com/v1/rerank')
  await draw().props.onSubmit({ preventDefault() {} })
  assert.ok(find(draw(), 'mineruSkipTlsVerify'))
  find(draw(), 'mineruUrl').props.onChange({ target: { value: 'https://example.org/v1' } })
  form.state.revision = 3
  await draw().props.onSubmit({ preventDefault() {} })
  assert.ok(JSON.stringify(draw()).includes('未保存'))
})

test('本库只改质量时不会保存全局固定模型，撤销覆盖保留其他字段', async () => {
  const row = { name:'示例', root:'vault', registration:'id', recognition:{keepImages:false} }
  const value = { ...defaults, root:'vault', parser:'smart', visionSelection:'fixed', visionProvider:'test', visionModel:'sample', libraries:[row] }
  const form = { state:{value, revision:1, status:'ready', writable:true}, async mutate(ops) {
    for (const op of ops) value[op.path[0]] = op.value
    this.state.revision++
    return true
  } }
  const page = clientHarness().settings(form)
  const save = () => page.draw().props.onSubmit({ preventDefault() {} })
  find(page.draw(),v=>v.type==='select' && !v.props.name).props.onChange({target:{value:'vault'}})
  input(page.draw(),'recognitionQuality').props.onChange({target:{value:'precise'}})
  await save()
  const saved = value.libraries[0].recognition
  assert.equal(saved.parseBudget,undefined)
  assert.equal(saved.visionModel,undefined)
  assert.equal(saved.parser,undefined)
  assert.equal(saved.keepImages,false)
  find(page.draw(), v=>v.type==='button' && text(v)==='恢复识别质量与参数继承').props.onClick()
  await save()
  assert.deepEqual({...value.libraries[0].recognition},{keepImages:false})
  page.close()
})
