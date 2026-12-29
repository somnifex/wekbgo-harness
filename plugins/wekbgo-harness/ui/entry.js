// @include queue
// DSH 的 Web 客户端按模块名加载插件，并共享宿主的 React 实例。
window.__ModuleLoader__.load({
  id: 'wekbgo-harness',
  factory(require) {
    const { createElement: h, useState, useEffect, useRef, useSyncExternalStore } = require('react')
    // Lucide 图标数据随插件离线分发，许可见 lib/LUCIDE-LICENSE.txt。
    const icons = {
      Library: [["path",{"d":"m16 6 4 14"}],["path",{"d":"M12 6v14"}],["path",{"d":"M8 8v12"}],["path",{"d":"M4 4v16"}]],
      Folder: [["path",{"d":"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"}]],
      FolderPlus: [["path",{"d":"M12 10v6"}],["path",{"d":"M9 13h6"}],["path",{"d":"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"}]],
      Star: [["path",{"d":"M11.525 2.295a.53.53 0 0 1 .95 0l2.31 4.679a2.123 2.123 0 0 0 1.595 1.16l5.166.756a.53.53 0 0 1 .294.904l-3.736 3.638a2.123 2.123 0 0 0-.611 1.878l.882 5.14a.53.53 0 0 1-.771.56l-4.618-2.428a2.122 2.122 0 0 0-1.973 0L6.396 21.01a.53.53 0 0 1-.77-.56l.881-5.139a2.122 2.122 0 0 0-.611-1.879L2.16 9.795a.53.53 0 0 1 .294-.906l5.165-.755a2.122 2.122 0 0 0 1.597-1.16z"}]],
      Pin: [["path",{"d":"M12 17v5"}],["path",{"d":"M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"}]],
      Trash2: [['path',{d:'M3 6h18'}],['path',{d:'M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6'}],['path',{d:'M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2'}],['path',{d:'M10 11v6'}],['path',{d:'M14 11v6'}]],
      Ellipsis: [["circle",{"cx":"12","cy":"12","r":"1"}],["circle",{"cx":"19","cy":"12","r":"1"}],["circle",{"cx":"5","cy":"12","r":"1"}]],
      Search: [["path",{"d":"m21 21-4.34-4.34"}],["circle",{"cx":"11","cy":"11","r":"8"}]],
      SlidersHorizontal: [["path",{"d":"M10 5H3"}],["path",{"d":"M12 19H3"}],["path",{"d":"M14 3v4"}],["path",{"d":"M16 17v4"}],["path",{"d":"M21 12h-9"}],["path",{"d":"M21 19h-5"}],["path",{"d":"M21 5h-7"}],["path",{"d":"M8 10v4"}],["path",{"d":"M8 12H3"}]],
      Settings: [["path",{"d":"M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915"}],["circle",{"cx":"12","cy":"12","r":"3"}]],
      FileText: [["path",{"d":"M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z"}],["path",{"d":"M14 2v5a1 1 0 0 0 1 1h5"}],["path",{"d":"M10 9H8"}],["path",{"d":"M16 13H8"}],["path",{"d":"M16 17H8"}]],
      ChevronRight: [["path",{"d":"m9 18 6-6-6-6"}]],
      ChevronDown: [["path",{"d":"m6 9 6 6 6-6"}]],
      List: [["path",{"d":"M3 5h.01"}],["path",{"d":"M3 12h.01"}],["path",{"d":"M3 19h.01"}],["path",{"d":"M8 5h13"}],["path",{"d":"M8 12h13"}],["path",{"d":"M8 19h13"}]],
      LayoutGrid: [["rect",{"width":"7","height":"7","x":"3","y":"3","rx":"1"}],["rect",{"width":"7","height":"7","x":"14","y":"3","rx":"1"}],["rect",{"width":"7","height":"7","x":"14","y":"14","rx":"1"}],["rect",{"width":"7","height":"7","x":"3","y":"14","rx":"1"}]],
      Upload: [["path",{"d":"M12 3v12"}],["path",{"d":"m17 8-5-5-5 5"}],["path",{"d":"M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"}]],
      RefreshCw: [["path",{"d":"M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"}],["path",{"d":"M21 3v5h-5"}],["path",{"d":"M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"}],["path",{"d":"M8 16H3v5"}]],
      X: [["path",{"d":"M18 6 6 18"}],["path",{"d":"m6 6 12 12"}]],
      Pencil: [["path",{"d":"M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z"}],["path",{"d":"m15 5 4 4"}]],
      FolderMinus: [["path",{"d":"M9 13h6"}],["path",{"d":"M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"}]],
      Database: [["ellipse",{"cx":"12","cy":"5","rx":"9","ry":"3"}],["path",{"d":"M3 5V19A9 3 0 0 0 21 19V5"}],["path",{"d":"M3 12A9 3 0 0 0 21 12"}]],
      ScanText: [["path",{"d":"M3 7V5a2 2 0 0 1 2-2h2"}],["path",{"d":"M17 3h2a2 2 0 0 1 2 2v2"}],["path",{"d":"M21 17v2a2 2 0 0 1-2 2h-2"}],["path",{"d":"M7 21H5a2 2 0 0 1-2-2v-2"}],["path",{"d":"M7 8h8"}],["path",{"d":"M7 12h10"}],["path",{"d":"M7 16h6"}]],
      Layers: [["path",{"d":"M12.83 2.18a2 2 0 0 0-1.66 0L2.6 6.08a1 1 0 0 0 0 1.83l8.58 3.91a2 2 0 0 0 1.66 0l8.58-3.9a1 1 0 0 0 0-1.83z"}],["path",{"d":"M2 12a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 12"}],["path",{"d":"M2 17a1 1 0 0 0 .58.91l8.6 3.91a2 2 0 0 0 1.65 0l8.58-3.9A1 1 0 0 0 22 17"}]],
    }
    function icon(name, size = 16, filled = false) {
      return h('svg', { width: size, height: size, viewBox: '0 0 24 24', 'aria-hidden': true,
        stroke: 'currentColor', strokeWidth: 1.8, strokeLinecap: 'round', strokeLinejoin: 'round', fill: filled ? 'currentColor' : 'none' },
        icons[name].map(([tag, attrs], key) => h(tag, { ...attrs, key })))
    }
    const button = (label, onClick, disabled = false) => h('button', { type: 'button', onClick, disabled }, label)
    const panelId = 'wekbgo-harness'
    const rootExample = 'D:\\WeKnowledge\\项目资料 或 ~/WeKnowledge'
    class ManagementError extends Error {
      constructor(error) {
        const message = typeof error === 'string' ? error : error?.message
        super(typeof message === 'string' && message.trim() ? message : '管理服务未连接')
      }
    }
    const tool = (name, label, onClick, disabled, pressed) => h('button', { type: 'button', className: 'wk-icon',
      'aria-label': label, title: label, onClick, disabled, 'aria-pressed': pressed }, icon(name, 16, pressed && name === 'Star'))
    const setting = (key, value) => ({ op: 'set', path: [key], value })
    const directoryName = root => root.split(/[\\/]/).filter(Boolean).pop() || root
    function catalog({ root, libraries = [], librariesInitialized }) {
      if (librariesInitialized || !root) return libraries
      return libraries.some(item => item.root === root) ? libraries : [{ root, name: directoryName(root) }, ...libraries]
    }
    async function checkedRoot(root, others, signal) {
      const result = await settingsRequest('checkRoot', { root, others: others.map(item => item.root) }, signal)
      if (!result.root) throw new Error('目录不可用')
      signal?.throwIfAborted()
      if (result.token) {
        const checked = await settingsRequest('checkRoot', {}, signal, result.token)
        if (checked.root !== result.root) throw new Error('请重新确认知识库目录')
      }
      return result.root
    }
    function Modal({ title, close, children, busy, className }) {
      const ref = useRef()
      useEffect(() => {
        const el = ref.current
        el.showModal()
        return () => el.close()
      }, [])
      return h('dialog', { ref, className, 'aria-label': title, onCancel: e => { e.preventDefault(); if (!busy) close() } },
        h('header', { className: 'wk-bar' }, h('h2', null, title), tool('X', '关闭', close, busy)), children)
    }
    async function saveLibraries(form, rows, target) {
      const { value, revision } = form.state
      const libraries = catalog(value)
      const ops = []
      if (target) {
        target.registration = crypto.randomUUID()
        target.smartDefault = true
        target.root = await checkedRoot(target.root, libraries)
        if (!libraries.length) ops.push(setting('root', target.root))
      }
      ops.push(setting('libraries', rows), setting('librariesInitialized', true))
      if (!await form.mutate(ops, revision)) throw new Error('设置已更新，未保存，请重新打开')
    }
// @include libraries
// @include imports
// @include workspace
// @include reader
// @include review
// @include manager
// @shared
// @include recognition
// @include settings
// @include styles
    return {
      inject: ['slots', 'configForms'],
      apply(ctx) {
        ctx.slots.inject('conversation.input.left', () => ctx.slots.register({
          name: 'conversation.input.left', id: panelId, order: 20, inject: sessionId => ({ sessionId }),
        }, ({ sessionId }) => sessionId && h(ChatLibraries, { key: sessionId, sessionId, store: ctx.configForms.get(panelId) })))
        ctx.slots.inject('sidebar.panellist', () => ctx.slots.register({
          name: 'sidebar.panellist', id: panelId, order: 25, label: () => 'WeKBGo 知识库',
        }, ({ size }) => icon('Library', size)))
        ctx.slots.inject('main', () => ctx.slots.register({ name: 'main', key: panelId },
          () => h(Workspace, { ctx, store: ctx.configForms.get(panelId) })))
        ctx.slots.inject('plugins.row.config', () => ctx.slots.register({
          name: 'plugins.row.config', key: 'wekbgo-harness#wekbgo-harness', locale: 'wekbgo-harness',
        }, ({ view, form }) => view === 'summary' ? 'WeKBGo-Harness' : h(Settings, { form, ctx })))
      },
    }
  },
  meta: () => ({ stylesheets: {} }),
})
