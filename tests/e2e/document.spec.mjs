import { test, expect } from '@playwright/test'
import { channel, embeddingGate, login, mockOrigin, origin, unique, user } from './client.mjs'

test('文档解析选项校验、按原配置重新解析与更新分块设置', async () => {
  test.setTimeout(120000)
  const api = await login()
  const source = await channel(api, 'document')
  const { data: embedding } = await api('POST', '/models', {
    name: 'native', type: 'Embedding', channel_id: source.id,
    parameters: { embedding_parameters: { dimension: 768 } },
  }, 201)
  const { data: kb } = await api('POST', '/knowledge-bases', {
    name: unique('documents'), embedding_model_id: embedding.id,
  }, 201)
  const options = {
    summary_enabled: false,
    chunking_config: { chunk_size: 400, chunk_overlap: 0, separators: [] },
    parser_engine_overrides: { mineru_enable_formula: 'false' },
  }
  const file = new FormData()
  file.append('file', new File(['文档分块、解析和检索流程。'.repeat(80)], unique('doc') + '.txt', { type: 'text/plain' }))
  file.append('process_config', JSON.stringify(options))
  const { data: doc } = await api('POST', '/knowledge-bases/' + kb.id + '/knowledge/file', file)
  const path = '/knowledge/' + doc.id
  const check = async expected => {
    let result
    await expect.poll(async () => {
      result = (await api('GET', path)).data
      return result.parse_status
    }, { timeout: 30000 }).toMatch(/^(completed|failed)$/)
    expect(result.parse_status, result.error_message).toBe('completed')
    expect(result.metadata.process_overrides).toMatchObject(expected)
  }
  await check(options)
  const chunks = async () => (await api('GET', '/chunks/' + doc.id)).data.map(row => row.id).sort()
  const before = await chunks()
  expect(before.length).toBeGreaterThan(0)
  const versions = '/knowledge-bases/' + kb.id + '/knowledge/' + doc.id + '/versions'
  const history = (await api('GET', versions)).data
  for (const process_config of [
    { chunking_config: { chunk_size: -1 } },
    { chunking_config: { chunk_size: 99 } },
    { chunking_config: { chunk_size: 10001 } },
    { parser_engine_overrides: { unsupported_setting: '1' } },
    { parser_engine_overrides: { base_url: 'https://example.invalid' } },
  ]) {
    await api('POST', path + '/reparse', { process_config }, 400)
    await check(options)
    expect(await chunks()).toEqual(before)
    expect((await api('GET', versions)).data).toMatchObject({ revision: history.revision, total: history.total })
  }
  await api('POST', path + '/reparse', {})
  await check(options)
  let previous = options
  for (const chunk_size of [0, 100, 10000, 200]) {
    const updated = { ...options, chunking_config: { chunk_size, chunk_overlap: 0 } }
    const resubmit = () => api('POST', path + '/reparse', { process_config: updated }, [200, 409])
    const result = await resubmit()
    if (result.httpStatus === 409) {
      expect(result.error.code).toBe(1005)
      await check(previous)
      expect((await resubmit()).httpStatus).toBe(200)
    }
    await check(updated)
    previous = updated
  }
  expect((await api('GET', versions)).data.total).toBe(history.total)
})

test('重解析第二批向量被拒后原文档可下载、检索和重新解析', async () => {
  test.setTimeout(120000)
  const api = await login()
  const source = await channel(api, 'window')
  const { data: embedding } = await api('POST', '/models', {
    name: 'native', type: 'Embedding', channel_id: source.id,
    parameters: { embedding_parameters: { dimension: 768 } },
  }, 201)
  const { data: kb } = await api('POST', '/knowledge-bases', {
    name: unique('window'), embedding_model_id: embedding.id,
  }, 201)
  const base = '/knowledge-bases/' + kb.id
  const config = chunk_size => ({ summary_enabled: false, chunking_config: { chunk_size, chunk_overlap: 0 } })
  const query = '北岸站潮汐观测记录'
  const body = Array.from({ length: 1200 }, (_, i) => query + i + '，每小时记录水温和风速。').join('\n')
  const file = new FormData()
  file.append('file', new File([body], '北岸站.txt', { type: 'text/plain' }))
  file.append('process_config', JSON.stringify(config(10000)))
  const { data: doc } = await api('POST', base + '/knowledge/file', file)
  const path = '/knowledge/' + doc.id
  const detail = async () => (await api('GET', path)).data
  const chunks = async () => (await api('GET', '/chunks/' + doc.id)).data.map(row => row.id).sort()
  const wait = status => expect.poll(async () => (await detail()).parse_status, { timeout: 45000 }).toBe(status)
  await wait('completed')
  const before = await chunks()
  const { storage_size } = await detail()
  expect(storage_size).toBeGreaterThan(0)
  expect(before.length).toBeGreaterThan(0)
  await api('PUT', source.path, { base_url: mockOrigin + '/' + unique('reject-window') + '/v1' })
  await api('POST', path + '/reparse', { process_config: config(100) })
  await wait('failed')
  expect((await detail()).storage_size).toBe(storage_size)
  expect(await chunks()).toEqual(before)
  const { token } = await api('POST', '/auth/login', user)
  const download = await fetch(origin + '/api/v1' + path + '/download', { headers: { Authorization: 'Bearer ' + token } })
  expect(download.status).toBe(200)
  expect(Buffer.from(await download.arrayBuffer()).equals(Buffer.from(body))).toBe(true)
  await api('PUT', source.path, { base_url: mockOrigin + '/v1' })
  for (const mode of [{ disable_keywords_match: true }, { disable_vector_match: true }]) {
    const { data } = await api('POST', base + '/hybrid-search', { query_text: query, match_count: 5, vector_threshold: 0.1, ...mode })
    expect(data?.length).toBeGreaterThan(0)
    for (const hit of data) expect(before).toContain(hit.id)
  }
  await api('POST', path + '/reparse', { process_config: config(1000) })
  await wait('completed')
  expect((await chunks()).length).toBeGreaterThan(before.length)
})

test('取消解析后连续两次重解析，迟到向量不覆盖新分块', async () => {
  test.setTimeout(120000)
  const api = await login()
  const { name, gate } = embeddingGate()
  const source = await channel(api, 'cancel', name + '/v1')
  const { data: embedding } = await api('POST', '/models', {
    name: 'native', type: 'Embedding', channel_id: source.id,
    parameters: { embedding_parameters: { dimension: 768 } },
  }, 201)
  const { data: kb } = await api('POST', '/knowledge-bases', {
    name: unique('cancel'), embedding_model_id: embedding.id,
  }, 201)
  const file = new FormData()
  file.append('file', new File(['沿岸测量站记录每小时水位变化。'.repeat(70)], '测量站.txt', { type: 'text/plain' }))
  file.append('process_config', JSON.stringify({ summary_enabled: false }))
  const { data: doc } = await api('POST', '/knowledge-bases/' + kb.id + '/knowledge/file', file)
  const path = '/knowledge/' + doc.id
  const detail = async () => (await api('GET', path)).data
  const chunks = async () => (await api('GET', '/chunks/' + doc.id)).data.map(row => row.id).sort()
  const poll = { timeout: 30000 }
  let latest
  try {
    await expect.poll(async () => (await gate('GET')).waiting, poll).toBe(true)
    await api('POST', path + '/cancel-parse', {})
    await api('POST', path + '/cancel-parse', {})
    expect((await detail()).parse_status).toBe('cancelled')
    await api('PUT', source.path, { base_url: mockOrigin + '/v1' })
    for (const chunk_size of [500, 200]) {
      const process_config = { summary_enabled: false, chunking_config: { chunk_size, chunk_overlap: 0 } }
      await api('POST', path + '/reparse', { process_config })
      await expect.poll(async () => (await detail()).parse_status, poll).toBe('completed')
      expect((await detail()).metadata.process_overrides).toMatchObject(process_config)
      const current = await chunks()
      expect(current.length).toBeGreaterThan(latest?.length || 0)
      latest = current
    }
  } finally {
    await gate('POST')
  }
  await expect.poll(async () => (await gate('GET')).waiting, poll).toBe(false)
  expect(await chunks()).toEqual(latest)
  expect((await detail()).parse_status).toBe('completed')
})

test('文档摘要与分块问题分别生成，修改、删除与重新生成后回读', async () => {
  test.setTimeout(90000)
  const api = await login()
  const source = await channel(api, 'document', 'document/v1')
  const model = async (name, type = 'KnowledgeQA', parameters) => (await api('POST', '/models', {
    name, type, channel_id: source.id, parameters,
  }, 201)).data.id
  const embedding = await model('native', 'Embedding', { embedding_parameters: { dimension: 768 } })
  const summary = await model('chat')
  const questions = await model('questions')
  const { data: kb } = await api('POST', '/knowledge-bases', {
    name: unique('summary'), embedding_model_id: embedding, summary_model_id: summary,
    question_generation_config: { enabled: true, model_id: questions, question_count: 2 },
  }, 201)
  const path = '/knowledge-bases/' + kb.id
  try {
    const file = new FormData()
    file.append('file', new File(['沿海验潮站每天定时测量潮汐高度并整理为观测记录。'.repeat(8)],
      unique('tide') + '.txt', { type: 'text/plain' }))
    const { data: doc } = await api('POST', path + '/knowledge/file', file)
    const detail = async () => (await api('GET', '/knowledge/' + doc.id)).data
    await expect.poll(async () => (await detail()).summary_status, { timeout: 30000 }).toBe('completed')
    expect((await detail()).description).toBe('验潮站记录每日水位变化。')
    const list = async () => (await api('GET', '/chunks/' + doc.id)).data
    const generated = async () => (await list()).find(row => row.metadata?.generated_questions?.length)
    await expect.poll(async () => (await generated())?.metadata.generated_questions.length,
      { timeout: 20000 }).toBe(2)
    const chunk = await generated()
    const endpoint = '/chunks/by-id/' + chunk.id
    const read = async () => (await api('GET', endpoint)).data.metadata.generated_questions
    const url = endpoint + '/questions'
    const expected = ['潮汐在哪里记录？', '测量周期多长？']
    expect((await read()).map(item => item.question)).toEqual(expected)
    const { data: manual } = await api('PUT', url, { question: '哪个站点负责观测？' })
    const edited = { question_id: manual.id, question: '观测站如何记录？' }
    await api('PUT', url, edited)
    expect(await read()).toContainEqual(expect.objectContaining({ id: manual.id, question: edited.question }))
    await api('DELETE', url, { question_id: manual.id })
    expect((await read()).map(item => item.question)).toEqual(expected)
    const { data: regenerated } = await api('POST', url + '/regenerate', {})
    expect(regenerated.map(item => item.question)).toEqual(expected)
    expect(await read()).toEqual(regenerated)
  } finally {
    await api('DELETE', path, undefined, [200, 202])
  }
})

for (const name of ['interrupted', 'budget']) {
  test('手动生成摘要拒绝中断的结构化结果 ' + name, async () => {
    const api = await login()
    const source = await channel(api, 'interrupt', 'interrupted/v1')
    const { data: embedding } = await api('POST', '/models', {
      name: 'native', type: 'Embedding', channel_id: source.id,
      parameters: { embedding_parameters: { dimension: 768 } },
    }, 201)
    const { data: chat } = await api('POST', '/models', { name, type: 'KnowledgeQA', channel_id: source.id }, 201)
    const { data: kb } = await api('POST', '/knowledge-bases', {
      name: unique('interrupt'), embedding_model_id: embedding.id, summary_model_id: chat.id,
    }, 201)
    const base = '/knowledge-bases/' + kb.id
    try {
      const file = new FormData()
      file.append('file', new File(['观测站定时测量潮位并发布周报。'.repeat(15)], unique('weekly') + '.txt', { type: 'text/plain' }))
      file.append('process_config', JSON.stringify({ summary_enabled: false }))
      const { data: doc } = await api('POST', base + '/knowledge/file', file)
      const path = '/knowledge/' + doc.id
      const detail = async () => (await api('GET', path)).data
      await expect.poll(async () => (await detail()).parse_status, { timeout: 30000 }).toBe('completed')
      const { error } = await api('POST', path + '/regenerate-summary', {}, 400)
      expect(error.message).toContain(name === 'budget' ? 'completion budget' : 'INCOMPLETE')
      const result = await detail()
      expect(result.summary_status).toBe('failed')
      expect(result.description).toContain('观测站定时测量潮位')
      expect(result.description).not.toContain('不应发布的摘要')
    } finally {
      await api('DELETE', base, undefined, [200, 202])
    }
  })
}
