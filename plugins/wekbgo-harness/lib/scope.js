import { createHash } from 'node:crypto'
import { basename } from 'node:path'

// 对话只使用不含本地目录的稳定编号，实际路径始终取自宿主登记表。
export function createScopes(readLibraries) {
  const sessions = new Map()
  let closed = false
  function catalog() {
    return readLibraries().map(({ root, name }) => ({ root, name: name || basename(root),
      id: createHash('sha256').update(root).digest('hex').slice(0, 16) }))
  }
  function clear(id) {
    const previous = sessions.get(id)
    sessions.delete(id)
    previous?.controller.abort(new Error('对话知识库选择已更改'))
  }
  function prune(canKeep = () => true) {
    const valid = new Set(catalog().map(item => item.id))
    for (const [id, entry] of sessions) {
      if (entry.ids.some(key => !valid.has(key))) {
        clear(id)
        const ids = entry.ids.filter(key => valid.has(key))
        if (ids.length && canKeep(id)) sessions.set(id, { ids, controller: new AbortController() })
      }
    }
  }
  function selection({ sessionId, ids, expected }) {
    if (closed) throw new Error('插件已停用')
    if (typeof sessionId !== 'string' || !sessionId.trim() || sessionId.length > 512) throw new Error('无效会话')
    const libraries = catalog()
    if (ids !== undefined) {
      if (!Array.isArray(ids) || ids.length > libraries.length || new Set(ids).size !== ids.length ||
          ids.some(key => !libraries.some(row => row.id === key))) throw new Error('无效知识库')
      const old = sessions.get(sessionId)?.ids || []
      if (expected !== undefined && JSON.stringify(expected) !== JSON.stringify(old)) return { libraries, ids: [...old], conflict: true }
      if (ids.length === old.length && ids.every(id => old.includes(id))) return { libraries, ids: [...old] }
      clear(sessionId)
      if (ids.length) sessions.set(sessionId, { ids: [...ids], controller: new AbortController() })
    }
    return { libraries, ids: [...(sessions.get(sessionId)?.ids || [])] }
  }
  function selected(sessionId) {
    const entry = sessions.get(sessionId)
    return entry ? catalog().filter(row => entry.ids.includes(row.id)) : []
  }
  function resolve(sessionId, method, library) {
    const entry = sessions.get(sessionId)
    if (!entry) throw new Error('此对话未选择知识库')
    let rows = selected(sessionId)
    if (library !== undefined) rows = rows.filter(row => row.id === library)
    if (!rows.length) throw new Error('知识库未选中或已移除')
    if (rows.length > 1 && !['kb_search','kb_list'].includes(method)) {
      throw new Error('请用 library 指定一个已选知识库编号：' + JSON.stringify(rows.map(({ name, id }) => ({ name, id }))))
    }
    return { rows, signal: entry.controller.signal }
  }
  return { selection, selected, resolve, prune, clear, close() { closed = true; for (const id of sessions.keys()) clear(id) } }
}
