import { test, expect } from '@playwright/test'
import { channel, login, origin, unique, user } from './client.mjs'

async function library(api, name = unique('library')) {
  const source = await channel(api, 'library')
  const { data: model } = await api('POST', '/models', {
    name: 'native', type: 'Embedding', channel_id: source.id,
    parameters: { embedding_parameters: { dimension: 768 } },
  }, 201)
  const { data: kb } = await api('POST', '/knowledge-bases', { name, embedding_model_id: model.id }, 201)
  return { id: kb.id, path: '/knowledge-bases/' + kb.id }
}

test('目录递归、分页、改名和标签强制删除只作用于选定的知识库', async () => {
  const api = await login()
  const kb = await library(api)
  const other = await library(api)
  const create = async (base, folder) => {
    const { data } = await api('POST', base.path + '/knowledge/manual', {
      title: unique('资料'), status: 'draft', content: '目录验收 ' + folder,
    })
    await api('POST', '/knowledge/folder', { kb_id: base.id, knowledge_ids: [data.id], folder_path: folder })
    return data.id
  }
  const folders = ['Docs', 'Docs/a', 'Docs/a/b', 'docs/c', 'DocsX', '资料_%/Aa', '资料_X']
  const ids = []
  for (const folder of folders) ids.push(await create(kb, folder))
  const otherID = await create(other, '资料_%/Aa')
  await create(other, 'Docs')
  const query = async recursive => api('GET', kb.path + '/knowledge?page=1&page_size=2&folder_path=Docs&folder_recursive=' + recursive)
  const subtree = await query(true)
  expect(subtree.total).toBe(3)
  expect(subtree.data).toHaveLength(2)
  expect((await query(false)).total).toBe(1)
  await api('PUT', kb.path + '/knowledge/folders', { from: '资料_%', to: 'Archive' })
  for (const [id, folder] of [[ids[5], 'Archive/Aa'], [ids[6], '资料_X'], [otherID, '资料_%/Aa']]) {
    expect((await api('GET', '/knowledge/' + id)).data.folder_path).toBe(folder)
  }
  const { data: tag } = await api('POST', kb.path + '/tags', { name: unique('归档') }, [200, 201])
  await api('PUT', '/knowledge/tags', { updates: { [ids[0]]: [tag.id] } })
  const endpoint = kb.path + '/tags/' + tag.id
  await api('DELETE', endpoint, undefined, [400, 409])
  await api('DELETE', endpoint + '?force=true')
  await expect.poll(async () => (await api('GET', '/knowledge/' + ids[0], undefined, [200, 404])).httpStatus, { timeout: 20000 }).toBe(404)
  expect((await api('GET', '/knowledge/' + ids[1])).data.id).toBe(ids[1])
})

test('知识库和手工文档按字符校验名称，后缀只占一次长度', async () => {
  const api = await login()
  const name = '🌱'.repeat(255)
  const kb = await library(api, name)
  await api('POST', '/knowledge-bases', { name: name + '🌱' }, 400)
  for (const [title, status] of [['甲'.repeat(252), 200], ['乙'.repeat(253), 400], ['丙'.repeat(252) + '.MD', 200]]) {
    const { data } = await api('POST', kb.path + '/knowledge/manual', { title, content: '正文', status: 'draft' }, status)
    if (status === 200) expect(data.file_name.toLowerCase()).toBe(title.toLowerCase().replace(/\.md$/, '') + '.md')
  }
})

test('中文 TXT 预览按 UTF-8 分段，原件和历史下载保留源字节，恢复时校验修订', async () => {
  test.setTimeout(120000)
  const api = await login()
  const kb = await library(api)
  const { token } = await api('POST', '/auth/login', user)
  const raw = async (path, range) => {
    const response = await fetch(origin + '/api/v1' + path, {
      headers: { Authorization: 'Bearer ' + token, ...(range && { Range: range }) },
    })
    expect(response.status).toBe(range ? 206 : 200)
    if (range) expect(response.headers.get('content-range')).toBe('bytes 6-11/20')
    return Buffer.from(await response.arrayBuffer())
  }
  const original = Buffer.from('43656e744f53b3a3d3c3c3fcc1ee0d0a', 'hex')
  const file = (bytes, name, revision) => {
    const form = new FormData()
    form.append('file', new File([bytes], name, { type: 'text/plain' }))
    form.append('process_config', JSON.stringify({ summary_enabled: false }))
    if (revision) form.append('target_revision', revision)
    return form
  }
  const path = kb.path + '/knowledge'
  await api('POST', path + '/file', file(original, 'a'.repeat(252) + '.txt'), 400)
  const folder = ['a'.repeat(100), 'b'.repeat(100), 'c'.repeat(98)].join('/')
  const upload = file(original, '命令.TXT')
  upload.append('fileName', folder + '/命令.TXT')
  const { data: doc } = await api('POST', path + '/file', upload)
  const item = '/knowledge/' + doc.id
  const versions = path + '/' + doc.id + '/versions'
  const ready = async () => expect.poll(async () => (await api('GET', item)).data.parse_status, { timeout: 30000 }).toBe('completed')
  await ready()
  expect((await api('GET', item)).data.folder_path).toBe(folder)
  expect((await raw(item + '/preview', 'bytes=6-11')).toString()).toBe('常用')
  expect(await raw(item + '/download')).toEqual(original)
  const first = (await api('GET', versions)).data.revision
  const replacement = Buffer.from('第二版操作指南，恢复后可查看历史修订。')
  await api('POST', versions, file(replacement, 'a'.repeat(252) + '.txt', first), 400)
  expect((await api('GET', versions)).data).toMatchObject({ revision: first, total: 1 })
  expect(await raw(item + '/download')).toEqual(original)
  await api('POST', versions, file(replacement, '命令.txt', first))
  await expect.poll(async () => (await api('GET', versions)).data.total, { timeout: 30000 }).toBe(2)
  await ready()
  const history = (await api('GET', versions)).data
  expect(history.revision).not.toBe(first)
  expect(await raw(item + '/download')).toEqual(replacement)
  const old = versions + '/' + history.versions.find(v => v.version_number === 1).version_number
  expect(await raw(old + '/download')).toEqual(original)
  await api('POST', old + '/restore', { target_revision: first }, 409)
  await api('POST', old + '/restore', { target_revision: history.revision })
  await expect.poll(async () => (await raw(item + '/download')).equals(original), { timeout: 30000 }).toBe(true)
  const restored = (await api('GET', versions)).data
  expect(restored.versions.map(v => v.version_number).sort()).toEqual([1, 2, 3])
  expect(restored.revision).not.toBe(history.revision)
  expect(await raw(versions + '/2/download')).toEqual(replacement)
})

test('新版本向量被拒后旧版本仍可检索和替换', async () => {
  test.setTimeout(120000)
  const api = await login()
  const kb = await library(api)
  const initial = '北岸站潮汐观测记录'
  const upload = (body, revision) => {
    const file = new FormData()
    file.append('file', new File([body], '北岸站.txt', { type: 'text/plain' }))
    file.append('process_config', JSON.stringify({ summary_enabled: false }))
    if (revision) file.append('target_revision', revision)
    return file
  }
  const { data: doc } = await api('POST', kb.path + '/knowledge/file', upload(initial))
  const versions = kb.path + '/knowledge/' + doc.id + '/versions'
  const history = async () => (await api('GET', versions)).data
  const chunks = async () => (await api('GET', '/chunks/' + doc.id)).data.map(row => row.id).sort()
  const poll = { timeout: 45000, intervals: [500, 1000, 2000] }
  await expect.poll(async () => (await api('GET', '/knowledge/' + doc.id)).data.parse_status, poll).toBe('completed')
  const { revision } = await history()
  const original = await chunks()
  expect(original.length).toBeGreaterThan(0)
  await api('POST', versions, upload('E2E_REJECT_VECTOR 新版本', revision))
  await expect.poll(async () => {
    const { data } = await api('GET', kb.path + '/document-updates?tab=tasks')
    return data.items?.find(item => item.target_id === doc.id)?.status
  }, poll).toBe('failed')
  expect(await history()).toMatchObject({ revision, total: 1 })
  expect(await chunks()).toEqual(original)
  for (const mode of [{ disable_keywords_match: true }, { disable_vector_match: true }]) {
    const { data } = await api('POST', kb.path + '/hybrid-search', { query_text: initial, match_count: 3, vector_threshold: 0.1, ...mode })
    expect((data || []).map(row => row.knowledge_id)).toEqual([doc.id])
  }
  await api('POST', versions, upload('北岸站水温记录', revision))
  await expect.poll(async () => (await history()).total, poll).toBe(2)
})

test('检测近似文档，核对候选和修订后保留两份并查阅历史', async () => {
  test.setTimeout(120000)
  const api = await login()
  const kb = await library(api)
  const upload = async suffix => {
    const form = new FormData()
    const body = '河流观测站每天记录水温、水位和流量。每周核查设备，校准后归档。'.repeat(12) + suffix
    form.append('file', new File([body], '观测报告' + suffix + '.txt', { type: 'text/plain' }))
    form.append('process_config', JSON.stringify({ summary_enabled: false }))
    form.append('detection_mode', 'off')
    const { data } = await api('POST', kb.path + '/knowledge/file', form)
    await expect.poll(async () => (await api('GET', '/knowledge/' + data.id)).data.parse_status, { timeout: 30000 }).toBe('completed')
    return data.id
  }
  const target = await upload('甲')
  const source = await upload('乙')
  const path = kb.path + '/document-updates'
  const selection = { mode: 'quick', threshold: 60, batch_id: unique('detect'), knowledge_ids: [source] }
  expect((await api('POST', path + '/detect', selection)).data).toBe(1)
  let row
  await expect.poll(async () => {
    const list = (await api('GET', path + '?tab=pending')).data
    row = list.items?.find(item => item.knowledge_id === source)
    return Boolean(row)
  }, { timeout: 45000 }).toBe(true)
  const comparison = (await api('GET', path + '/compare?source=' + source + '&target=' + target)).data
  expect(comparison.target_revision).toBeTruthy()
  expect(comparison.blocks).toBeUndefined()
  const keep = revision => api('POST', path + '/batch', { action: 'keep', items: [{ id: row.id, revision }] })
  expect((await keep(row.revision + 1)).data[0].success).toBe(false)
  const history = async () => (await api('GET', path + '?tab=history')).data.total
  const before = await history()
  const results = await Promise.all([keep(row.revision), keep(row.revision)])
  expect(results.map(r => r.data[0].success).sort()).toEqual([false, true])
  expect(await history()).toBe(before + 1)
  expect((await api('GET', path + '?tab=pending')).data.total).toBe(0)
  for (const id of [source, target]) expect((await api('GET', '/knowledge/' + id)).data.id).toBe(id)
})

test('复制知识库后删除源文件，副本仍可下载完整原件', async () => {
  const api = await login()
  const kb = await library(api)
  const body = unique('原件独立保存')
  const form = new FormData()
  form.append('file', new File([body], '备份.txt', { type: 'text/plain' }))
  form.append('process_config', JSON.stringify({ summary_enabled: false }))
  const { data: doc } = await api('POST', kb.path + '/knowledge/file', form)
  const original = '/knowledge/' + doc.id
  await expect.poll(async () => (await api('GET', original)).data.parse_status, { timeout: 30000 }).toBe('completed')
  const { data: task } = await api('POST', '/knowledge-bases/copy', { source_id: kb.id })
  expect(task.target_id).not.toBe(kb.id)
  const progress = '/knowledge-bases/copy/progress/' + task.task_id
  await expect.poll(async () => (await api('GET', progress, undefined, [200, 404])).data?.status,
    { timeout: 30000 }).toBe('completed')
  const { data: copies } = await api('GET', '/knowledge-bases/' + task.target_id + '/knowledge')
  expect(copies).toHaveLength(1)
  expect(copies[0].id).not.toBe(doc.id)
  await api('DELETE', original)
  await expect.poll(async () => (await api('GET', original, undefined, [200, 404])).httpStatus, { timeout: 30000 }).toBe(404)
  const { token } = await api('POST', '/auth/login', user)
  const file = await fetch(origin + '/api/v1/knowledge/' + copies[0].id + '/download', {
    headers: { Authorization: 'Bearer ' + token }, redirect: 'error',
  })
  expect(file.status).toBe(200)
  expect(await file.text()).toBe(body)
})
