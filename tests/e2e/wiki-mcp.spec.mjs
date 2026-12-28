import { test, expect } from '@playwright/test'
import { origin, unique } from './client.mjs'
import { wikiFixture } from './wiki-fixture.mjs'

// Use the same public protocol as an external client. Keep the generated
// endpoint token inside this closure and out of response diagnostics.
function connection(endpoint) {
  let id = 0
  return async (method, params, expectedError) => {
    const response = await fetch(origin + '/mcp/' + endpoint.id, {
      method: 'POST', redirect: 'error',
      headers: {
        Accept: 'application/json, text/event-stream', 'Content-Type': 'application/json',
        Authorization: 'Bearer ' + endpoint.token, 'MCP-Protocol-Version': '2025-03-26',
      },
      body: JSON.stringify({ jsonrpc: '2.0', id: ++id, method, params }),
    })
    expect(response.status, method).toBe(200)
    const text = await response.text()
    const body = JSON.parse(text.startsWith('{') ? text : text.split('\n').find(s => s.startsWith('data:')).slice(5))
    expect(body.error?.code, method).toBe(expectedError)
    return body.result
  }
}

test('MCP 客户端在指定库内读取 Wiki 目录、搜索、页面和文档', async () => {
  const { api, kb, source, doc } = await wikiFixture()
  const userID = (await api('GET', '/auth/me')).data.user.id
  const userRoles = '/iam/users/' + userID + '/roles'
  const grants = '/iam/knowledge-bases/' + kb.id + '/role-grants'
  const code = unique('wiki_reader').replaceAll('-', '_')
  const { data: role } = await api('POST', '/iam/roles', {
    code, name: code, kind: 'business', assignable_to_key: true,
    permissions: ['kb.view', 'asset.view', 'search.execute'].map(action => ({ action, allowed: true })),
  }, 201)
  let assignment, endpoint, grant
  try {
    assignment = (await api('POST', userRoles, { role_id: role.id }, 201)).data
    grant = await api('PUT', grants, { role_id: role.id, mode: 'inherit' })
    const tools = ['wiki_search', 'wiki_read_page', 'wiki_index', 'list_documents']
    endpoint = (await api('POST', '/mcp-endpoints', {
      name: unique('wiki'), tools, knowledge_base_ids: [kb.id], user_role_ids: [assignment.id],
    }, 201)).data
    const rpc = connection(endpoint)
    const init = await rpc('initialize', { protocolVersion: '2025-03-26', capabilities: {}, clientInfo: { name: 'wiki-e2e', version: '1' } })
    expect(init.capabilities.tools).toBeDefined()
    const permissions = '/knowledge-bases/' + kb.id + '/permissions'
    const { settings } = (await api('GET', permissions)).data
    expect(settings.published).toBe(false)
    expect((await rpc('tools/list', {})).tools).toEqual([])
    await api('PUT', permissions, { ...settings, published: true })
    expect((await rpc('tools/list', {})).tools.map(t => t.name).sort()).toEqual(tools.sort())
    const call = async (name, args) => {
      const result = await rpc('tools/call', { name, arguments: args })
      expect(result.isError, name).not.toBe(true)
      return result.content.map(c => c.text).join('\n')
    }
    const scope = { knowledge_base_id: kb.id }
    expect(await call('wiki_index', scope)).toContain(source.title)
    expect(await call('wiki_search', { query: source.title, knowledge_base_ids: [kb.id] })).toContain(source.slug)
    expect(await call('wiki_read_page', { ...scope, slug: source.slug })).toContain('沿岸站点')
    expect(await call('list_documents', scope)).toContain(doc.id)
    await api('DELETE', grants + '/' + role.id)
    grant = null
    expect((await rpc('tools/list', {})).tools).toEqual([])
    // mcp-go rejects tools absent from the filtered catalog as invalid params.
    await rpc('tools/call', { name: 'wiki_index', arguments: scope }, -32602)
  } finally {
    if (endpoint) await api('DELETE', '/mcp-endpoints/' + endpoint.id)
    if (grant) await api('DELETE', grants + '/' + role.id)
    if (assignment) await api('DELETE', userRoles + '/' + assignment.id)
    await api('DELETE', '/iam/roles/' + role.id)
  }
})
