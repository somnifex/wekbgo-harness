import { test, expect } from '@playwright/test'
import { channel, login, mockOrigin, unique } from './client.mjs'

let api
test.beforeAll(async () => { api = await login() })
const model = { type: 'KnowledgeQA', name: 'chat' }

test('模型创建、批量逐行反馈、重复复制、跨渠道复制和启停', async () => {
  const a = await channel(api, 'source')
  const b = await channel(api, 'target')
  const batch = { models: [model, model, { type: 'Embedding', name: 'native' }, { type: 'Rerank', name: 'rank' }] }
  const { data } = await api('POST', a.path + '/models', batch)
  expect(data.map(r => r.index)).toEqual([0, 1, 2, 3])
  expect(data.map(r => r.error || '')).toEqual(['', 'duplicate model', 'embedding dimension is required', ''])
  const copy = '/models/' + data[0].model.id + '/copy'
  const label = { display_name: 'copy' }
  await api('POST', copy, label, 409)
  const result = await api('POST', copy, { ...label, channel_id: b.id }, 201)
  expect(result.data.channel_id).toBe(b.id)
  await api('POST', copy, { ...label, name: 'new-name' }, 201)
  expect((await api('GET', a.path)).data.model_count).toBe(3)
  await api('DELETE', a.path, undefined, 409)
  await api('PUT', b.path, { status: 'disabled' })
  await api('POST', b.path + '/models', batch, 409)
  await api('POST', copy, { ...label, channel_id: b.id, name: 'another' }, 409)
  await api('PUT', b.path, { status: 'active' })
  await api('DELETE', '/models/' + result.data.id)
  await api('DELETE', b.path)
})

test('同名并发写入与渠道更新串行化，删除不产生孤立模型', async () => {
  const a = await channel(api, 'concurrency')
  const add = () => api('POST', '/models', { ...model, channel_id: a.id }, [201, 400, 409])
  const results = await Promise.all([add(), add(), add(), api('PUT', a.path, { name: unique('updated') })])
  expect(results.filter(r => r.httpStatus === 201)).toHaveLength(1)
  expect((await api('GET', a.path)).data.model_count).toBe(1)
  const b = await channel(api, 'race')
  const [create, remove] = await Promise.all([
    api('POST', '/models', { ...model, channel_id: b.id }, [201, 404]),
    api('DELETE', b.path, undefined, [200, 409]),
  ])
  expect([[201, 409], [404, 200]]).toContainEqual([create.httpStatus, remove.httpStatus])
})

test('轮换凭据、保留未传字段、清除及已存模型复测', async () => {
  const a = await channel(api, 'rotate')
  const saved = await api('POST', '/models', { ...model, channel_id: a.id }, 201)
  const check = async () => (await api('POST', '/initialization/remote/check', { modelId: saved.data.id })).data.available
  expect(await check()).toBe(true)
  await api('PUT', a.path, { base_url: mockOrigin + '/rotated' })
  expect(await check()).toBe(false)
  await api('PUT', a.path + '/credentials', { api_key: 'fixture-b', custom_headers: { 'X-Fixture': 'verified' } })
  await api('PUT', a.path, { name: unique('renamed') })
  expect(await check()).toBe(true)
  await api('DELETE', a.path + '/credentials/custom_headers')
  expect(await check()).toBe(false)
  await api('DELETE', a.path + '/credentials/api_key')
  expect((await api('GET', a.path)).data.credentials.api_key.configured).toBe(false)
})

test('连接测试不把上游错误和无效向量视为成功', async () => {
  const a = await channel(api, 'probe')
  const probe = async (path, modelName, options) => (await api('POST', '/initialization/' + path, {
    channelId: a.id, modelName, ...options,
  })).data
  for (const name of ['error-400', 'error-401', 'error-403', 'error-404', 'error-429', 'error-500', 'malformed']) {
    expect((await probe('remote/check', name)).available, name).toBe(false)
  }
  expect((await probe('remote/check', 'compat')).available).toBe(true)
  for (const mode of ['ok', 'reject', 'reasoning', 'blank', 'length', 'incomplete']) {
    const vision = await probe('remote/check', 'probe-image-' + mode, { vision: true })
    expect(vision.available, mode).toBe(mode === 'ok')
  }
  const { data: visionModel } = await api('POST', '/models', {
    channel_id: a.id, name: 'probe-image-ok', type: 'VLLM',
  }, 201)
  const savedVision = await api('POST', '/initialization/remote/check', { modelId: visionModel.id, vision: true })
  expect(savedVision.data.available).toBe(true)
  expect(await probe('embedding/test', 'native')).toMatchObject({ available: true, dimension: 768 })
  expect((await probe('embedding/test', 'empty')).available).toBe(false)
  expect((await probe('embedding/test', 'fixed', { dimension: 1024, supportsDimensionOverride: true })).available).toBe(false)
  const fixed = await api('POST', '/models', {
    channel_id: a.id, name: 'fixed', type: 'Embedding',
    parameters: { embedding_parameters: { dimension: 1024, supports_dimension_override: true } },
  }, 201)
  const retest = await api('POST', '/initialization/embedding/test', { modelId: fixed.data.id })
  expect(retest.data.available).toBe(false)
  expect((await probe('rerank/check', 'rank')).available).toBe(true)
  const { data: aliyun } = await api('POST', '/model-channels', {
    name: unique('aliyun'), provider: 'aliyun', api_key: 'fixture-a', base_url: mockOrigin + '/compatible-mode/v1',
  })
  expect(await probe('embedding/test', 'tongyi-embedding-vision-plus', {
    channelId: aliyun.id, spec: { compat: { api: 'dashscope-embeddings' }, input: ['text', 'image'] },
  }))
    .toMatchObject({ available: true, dimension: 1024 })
  const { data: openai } = await api('POST', '/model-channels', {
    name: unique('asr'), provider: 'openai', api_key: 'fixture-a', base_url: mockOrigin + '/v1',
  })
  expect((await probe('asr/check', 'whisper-1', { channelId: openai.id })).available).toBe(true)
  await api('PUT', '/model-channels/' + openai.id, { base_url: mockOrigin + '/unavailable' })
  expect((await probe('asr/check', 'whisper-1', { channelId: openai.id })).available).toBe(false)
})

test('仅缺少模型列表的纯重排渠道允许推理回退', async () => {
  for (const base of ['rank', 'denied']) {
    const a = await channel(api, base, base)
    await api('POST', a.path + '/test', undefined, 400)
    await api('POST', '/models', { type: 'Rerank', name: 'rank', channel_id: a.id }, 201)
    await api('POST', a.path + '/test', undefined, base === 'rank' ? 200 : 400)
    await api('POST', '/models', { ...model, channel_id: a.id }, 201)
    await api('POST', a.path + '/test', undefined, 400)
  }
})
