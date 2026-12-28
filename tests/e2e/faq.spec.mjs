import { test, expect } from '@playwright/test'
import { channel, embeddingGate, login, mockOrigin, unique } from './client.mjs'

async function faqLibrary() {
  const api = await login()
  const source = await channel(api, 'faq')
  const { data: embedding } = await api('POST', '/models', {
    name: 'native', type: 'Embedding', channel_id: source.id,
    parameters: { embedding_parameters: { dimension: 768 } },
  }, 201)
  const { data: kb } = await api('POST', '/knowledge-bases', {
    name: unique('faq'), type: 'faq', embedding_model_id: embedding.id,
  }, 201)
  const path = '/knowledge-bases/' + kb.id + '/faq'
  return { api, path, source }
}

for (const scenario of ['追加不同题', '追加同题', '替换']) {
  test('问答并发写入保留用户新增答案 ' + scenario, async () => {
    test.setTimeout(75000)
    const { api, path, source } = await faqLibrary()
    const { name, gate } = embeddingGate()
    const existing = { standard_question: '原站点在哪里？', answers: ['东岸'] }
    const incoming = { standard_question: '新站点在哪里？', answers: ['西岸'] }
    const manual = { standard_question: scenario === '追加同题' ? incoming.standard_question : '几点开放？', answers: ['九点'] }
    await api('POST', path + '/entry', existing)
    await api('PUT', source.path, { base_url: mockOrigin + '/' + name + '/v1' })
    const mode = scenario === '替换' ? 'replace' : 'append'
    const { data } = await api('POST', path + '/entries', { entries: [incoming], mode })
    const poll = { timeout: 25000 }
    try {
      await expect.poll(async () => (await gate('GET')).waiting, poll).toBe(true)
      await api('PUT', source.path, { base_url: mockOrigin + '/v1' })
      await api('POST', path + '/entry', manual)
    } finally {
      await gate('POST')
    }
    let result
    await expect.poll(async () => {
      result = (await api('GET', '/faq/import/progress/' + data.task_id)).data
      return result.status
    }, poll).toMatch(/^(completed|failed)$/)
    const appended = scenario === '追加不同题'
    const expected = appended ? [existing, manual, incoming] : [existing, manual]
    const rows = (await api('GET', path + '/entries?page=1&page_size=20')).data
    expect(rows.total).toBe(expected.length)
    expect(rows.data).toEqual(expect.arrayContaining(expected.map(row => expect.objectContaining(row))))
    expect(result.status).toBe(appended ? 'completed' : 'failed')
    expect(result.success_count ?? 0).toBe(appended ? 1 : 0)
  })
}

test('问答库第二批向量被拒后保留首批，替换失败不删除已有条目', async () => {
  test.setTimeout(100000)
  const { api, path } = await faqLibrary()
  const submit = async (entries, mode, expected) => {
    const { data } = await api('POST', path + '/entries', { entries, mode })
    let result
    await expect.poll(async () => {
      result = (await api('GET', '/faq/import/progress/' + data.task_id)).data
      return result.status
    }, { timeout: 25000 }).toMatch(/^(completed|failed)$/)
    expect(result.status).toBe(expected)
    return result
  }
  const questions = async () => {
    const { data } = await api('GET', path + '/entries?page=1&page_size=100')
    expect(data.data.length).toBe(data.total)
    return data.data.map(row => row.standard_question).sort()
  }
  const first = Array.from({ length: 50 }, (_, i) => ({ standard_question: '观测站编号' + i + '在哪里？', answers: ['河岸' + i] }))
  const rejected = { standard_question: 'E2E_REJECT_VECTOR 观测站？', answers: ['待核对'] }
  const initial = first.map(row => row.standard_question).sort()
  const failed = await submit([...first, rejected], 'append', 'failed')
  expect(failed).toMatchObject({ total: 51, processed: 50, success_count: 50, added_count: 50 })
  expect(await questions()).toEqual(initial)
  const replacement = first.map(row => ({ ...row, standard_question: '新' + row.standard_question }))
  const rolledBack = await submit([...replacement, rejected], 'replace', 'failed')
  expect(rolledBack.success_count ?? 0).toBe(0)
  expect(await questions()).toEqual(initial)
  expect((await submit([replacement[0]], 'append', 'completed')).success_count).toBe(1)
  expect(await questions()).toEqual([...initial, replacement[0].standard_question].sort())
})

test('问答库单条创建、追加、仅校验与替换保留推荐及启用状态', async () => {
  const { api, path } = await faqLibrary()
  const list = async () => (await api('GET', path + '/entries?page=1&page_size=20')).data.data
  const upload = async (entries, mode = 'append', dry_run = false) => {
    const { data } = await api('POST', path + '/entries', { entries, mode, dry_run })
    let status
    await expect.poll(async () => {
      status = (await api('GET', '/faq/import/progress/' + data.task_id)).data
      return status.status
    }, { timeout: 25000 }).toMatch(/^(completed|failed)$/)
    expect(status.status, status.message).toBe('completed')
    expect(status.processed).toBe(entries.length)
    return status
  }
  const one = { standard_question: '周末可以预约吗？', answers: ['可以'], is_recommended: false }
  const two = { standard_question: '开放时间？', answers: ['上午九点'], is_enabled: false, is_recommended: false }
  const three = { standard_question: '地点在哪里？', answers: ['东门'] }
  await api('POST', path + '/entry', one)
  expect(await list()).toEqual([expect.objectContaining(one)])
  const four = { standard_question: '预约入口？', answers: ['官网'], is_enabled: false, is_recommended: true }
  const initial = await upload([two, three, four])
  expect(initial.success_count).toBe(3)
  const rows = await list()
  expect(rows).toHaveLength(4)
  expect(rows).toEqual(expect.arrayContaining([expect.objectContaining(two), expect.objectContaining(four), expect.objectContaining({ ...three, is_recommended: true })]))
  const merged = await upload([{ standard_question: two.standard_question, answers: ['上午十点'] }])
  expect(merged.merged_count).toBe(1)
  expect((await list()).find(row => row.standard_question === two.standard_question)).toMatchObject({
    is_enabled: false, is_recommended: false,
  })
  const preview = await upload([one], 'replace', true)
  expect(preview.dry_run).toBe(true)
  expect(await list()).toHaveLength(4)
  await upload([two], 'replace')
  expect(await list()).toEqual([expect.objectContaining(two)])
  const repeated = await upload([two], 'replace')
  expect(repeated).toMatchObject({ success_count: 0, skipped_count: 1 })
  expect((await api('GET', '/faq/import/progress/' + initial.task_id)).data).toMatchObject({ success_count: 3, processed: 3 })
  const more = Array.from({ length: 201 }, (_, i) => ({ standard_question: '站点' + i + '的编号？', answers: [String(i)] }))
  expect((await upload(more)).success_count).toBe(201)
  expect((await api('GET', path + '/entries?page=1&page_size=20')).data.total).toBe(202)
})
