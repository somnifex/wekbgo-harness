import { test, expect } from '@playwright/test'
import { readFileSync, writeFileSync } from 'node:fs'
import { channel, login, origin, unique, user } from './client.mjs'

test('检索实例能力与知识库绑定保持一致', async () => {
  const api = await login()
  const { data: types } = await api('GET', '/vector-stores/types')
  expect(types.map(row => row.type).sort()).toEqual([
    'doris', 'elasticsearch', 'milvus', 'opensearch', 'qdrant', 'tencent_vectordb', 'weaviate',
  ])
  const { data: stores } = await api('GET', '/vector-stores')
  const active = stores.filter(row => row.source === 'env' && row.available)
  expect(active.length).toBeGreaterThan(0)
  if (process.env.E2E_SEARCH_ENGINE) {
    expect(active.map(row => row.id)).toEqual(['__env_' + process.env.E2E_SEARCH_ENGINE + '__'])
    expect(active[0].capabilities.keyword).toBe(true)
    expect(active[0].capabilities.vector).toBe(process.env.E2E_SEARCH_ENGINE !== 'elasticsearch_v7')
  }
  for (const store of active) {
    expect(store.readonly).toBe(true)
    expect((await api('GET', '/vector-stores/' + store.id)).data.capabilities).toEqual(store.capabilities)
  }
  const { data: kb } = await api('POST', '/knowledge-bases', { name: unique('retrieval') }, 201)
  const path = '/knowledge-bases/' + kb.id
  try {
    expect(kb.indexing_strategy.vector_enabled).toBe(active.some(s => s.capabilities.vector))
    expect(kb.indexing_strategy.keyword_enabled).toBe(active.some(s => s.capabilities.keyword))
    await api('PUT', path, { name: unique('renamed'), vector_store_id: active[0].id }, [200, 400])
    const saved = (await api('GET', path)).data
    expect(saved.vector_store_id ?? null).toBe(kb.vector_store_id ?? null)

    const input = pausedDrive(kb.id)
    await api('POST', '/datasource', { ...input, status: 'active' }, 400)
    const drive = await api('POST', '/datasource', input, 201)
    expect(drive.id).toBeTruthy()
    const stored = await api('GET', '/datasource/' + drive.id)
    expect(stored.sync_deletions).toBe(false)
    expect(stored.config?.credentials).toBeUndefined()
    await checkDriveEdits(api, drive, stored)
  } finally {
    await api('DELETE', path, undefined, [200, 202])
  }
})

test('同一检索实例的两个知识库分别召回，删除后只保留另一个库的文档', async () => {
  test.setTimeout(120000)
  const api = await login()
  const { E2E_RECALL_PHASE: phase, E2E_RECALL_FILE: fileName } = process.env
  const { paths, docs } = phase === 'read'
    ? JSON.parse(readFileSync(fileName, 'utf8'))
    : { paths: [], docs: [] }
  const checkIndex = async (expected, immediate = false) => {
    const driver = process.env.E2E_SEARCH_ENGINE
    if (!['elasticsearch_v7', 'elasticsearch_v8', 'opensearch'].includes(driver)) return
    const index = driver === 'opensearch' ? 'test_library_768' : 'test_library'
    const url = 'http://127.0.0.1:' + Number(process.env.E2E_INDEX_PORT) + '/' + index + '/_search?_source=knowledge_id'
    const read = async () => {
      const res = await fetch(url, { redirect: 'error' })
      expect(res.ok).toBe(true)
      const { hits } = await res.json()
      return hits.hits.map(hit => hit._source.knowledge_id).sort()
    }
    if (immediate) expect(await read()).toEqual([...expected].sort())
    else await expect.poll(read, { timeout: 15000 }).toEqual([...expected].sort())
  }
  const text = '松林项目年度检索验收'
  const search = async (i, flags = {}) => {
    const { data } = await api('POST', paths[i] + '/hybrid-search', {
      query_text: text, match_count: 4, vector_threshold: 0.1, ...flags,
    })
    return (data || []).map(hit => hit.knowledge_id)
  }
  const upload = async () => {
    const source = await channel(api, 'retrieval')
    const { data: embedding } = await api('POST', '/models', {
      name: 'native', type: 'Embedding', channel_id: source.id,
      parameters: { embedding_parameters: { dimension: 768 } },
    }, 201)
    for (let i = 0; i < 2; i++) {
      const { data: kb } = await api('POST', '/knowledge-bases', {
        name: unique('isolation'), embedding_model_id: embedding.id,
      }, 201)
      paths.push('/knowledge-bases/' + kb.id)
      const file = new FormData()
      file.append('file', new File([text], unique('isolation') + '.txt', { type: 'text/plain' }))
      file.append('process_config', JSON.stringify({ summary_enabled: false }))
      const { data: doc } = await api('POST', paths[i] + '/knowledge/file', file)
      docs.push(doc.id)
      await expect.poll(async () => (await api('GET', '/knowledge/' + doc.id)).data.parse_status,
        { timeout: 30000 }).toBe('completed')
    }
  }
  try {
    if (phase !== 'read') await upload()
    expect(new Set(docs).size).toBe(2)
    const modes = [{ disable_vector_match: true }]
    if (process.env.E2E_SEARCH_ENGINE !== 'elasticsearch_v7') modes.push({ disable_keywords_match: true }, {})
    for (const flags of modes) {
      for (const i of [0, 1]) {
        await expect.poll(() => search(i, flags), { timeout: 10000 }).toEqual([docs[i]])
      }
    }
    await checkIndex(docs)
    if (phase === 'write') {
      writeFileSync(fileName, JSON.stringify({ paths, docs }), { flag: 'wx' })
      return
    }
    const docPath = '/knowledge/' + docs[0]
    const { data: deletion } = await api('DELETE', docPath)
    expect(deletion.task_id).toBeTruthy()
    // The worker removes the document row after the index cleanup succeeds.
    await expect.poll(async () => (await api('GET', docPath, undefined, [200, 404])).httpStatus,
      { timeout: 20000 }).toBe(404)
    await checkIndex([docs[1]], true)
    await expect.poll(() => search(0), { timeout: 20000 }).toEqual([])
    expect(await search(1)).toEqual([docs[1]])
  } finally {
    if (phase !== 'write') {
      for (const path of paths) await api('DELETE', path, undefined, [200, 202])
    }
  }
  await checkIndex([])
})

async function checkDriveEdits(api, created, initial) {
  const path = '/datasource/' + created.id
  expect(Date.parse(created.updated_at)).toBe(Date.parse(initial.updated_at))
  const sync_schedule = '0 0 12 * * *'
  const saved = await api('PATCH', path + '/sync-settings', { updated_at: created.updated_at, sync_schedule })
  expect(saved.sync_schedule).toBe(sync_schedule)
  expect(saved.updated_at).not.toBe(initial.updated_at)
  const stale = { updated_at: initial.updated_at }
  await api('PUT', path, { ...stale, name: '过期编辑' }, 409)
  await api('PATCH', path + '/sync-settings', { ...stale, sync_schedule: '' }, 409)
  await api('PUT', path + '/credentials', { ...stale, credentials: { bot_id: 'stale' } }, 409)
  await api('DELETE', path + '/credentials/credentials?updated_at=' + encodeURIComponent(initial.updated_at), undefined, 409)
  const current = await api('GET', path)
  expect(current).toMatchObject({ name: initial.name, status: 'paused', sync_schedule, updated_at: saved.updated_at })
  const manual = await api('PATCH', path + '/sync-settings', { sync_schedule: '' })
  expect(manual.sync_schedule).toBe('')
  expect(manual.status).toBe('paused')
}

function pausedDrive(id) {
  return {
    knowledge_base_id: id, name: unique('drive'), type: 'wecom_drive',
    config: { settings: {}, resource_ids: [] }, status: 'paused', sync_deletions: true,
  }
}

test('浏览器检查 Milvus 配置和微盘凭据表单', async ({ page }) => {
  test.setTimeout(90000)
  page.setDefaultTimeout(9000)
  page.setDefaultNavigationTimeout(30000)
  const api = await login()
  const { data: kb } = await api('POST', '/knowledge-bases', { name: unique('drive-ui') }, 201)
  try {
    const input = pausedDrive(kb.id)
    const drive = await api('POST', '/datasource', input, 201)
    await page.goto(origin + '/login')
    await page.getByPlaceholder('输入邮箱地址').fill(user.email)
    await page.getByPlaceholder('输入密码').fill(user.password)
    await page.locator('input[type=password]').press('Enter')
    await page.waitForURL('**/platform/**')
    const skip = page.locator('.guide:visible').getByRole('button', { name: /^跳过(引导)?$/ }).first()
    await page.addLocatorHandler(skip, async () => skip.click())
    await page.goto(origin + '/platform/settings?section=vectorstore')
    await page.locator('.store-card--add').click()
    const drawer = page.locator('.setting-drawer__body:visible').last()
    await drawer.locator('.t-select').first().click()
    await page.locator('.t-select-option:visible').filter({ hasText: 'Milvus' }).click()
    await drawer.locator('.advanced-toggle').click()
    await expect(drawer.getByText('距离度量', { exact: true })).toBeVisible()
    await expect(drawer.getByText('分词器', { exact: true })).toBeVisible()
    const analyzer = drawer.locator('.form-item').filter({ hasText: '分词器' }).locator('.t-select')
    await analyzer.click()
    await page.locator('.t-select-option:visible').filter({ hasText: '多语言' }).click()
    await expect(analyzer.locator('input').first()).toHaveValue('多语言')
    await page.goto(origin + '/platform/knowledge-bases/' + kb.id)
    await page.locator('.kb-settings-button:visible').first().click({ timeout: 30000 })
    await page.getByRole('dialog', { name: '知识库设置' }).getByText('数据源', { exact: true }).click()
    await page.locator('.ds-card').filter({ hasText: input.name }).click()
    await page.getByRole('button', { name: '配置', exact: true }).click()
    await expect(drawer.getByText('机器人 ID')).toBeVisible()
    await expect(drawer.getByText('机器人密钥')).toBeVisible()
    await expect(drawer.locator('input[type=password]').first()).toHaveValue('')
    await checkDrivePicker(page, drawer, drive.id)
    const path = '/datasource/' + drive.id
    const footer = page.locator('.setting-drawer__footer-right:visible').last()
    const next = footer.getByRole('button', { name: '下一步' })
    const save = footer.getByRole('button', { name: '保存', exact: true })
    await next.click()
    await save.click()
    await expect(save).toBeHidden()
    await expect(page.locator('.ds-card').filter({ hasText: input.name })).toBeVisible()
    const saved = await api('GET', path)
    expect(saved.config.resource_ids).toEqual(['file:a'])
    expect(saved.status).toBe('paused')
    expect(saved.config.settings.wecom_names['file:a'].name).toBe('观测报告')
    await page.locator('.ds-card').filter({ hasText: input.name }).click()
    await page.getByRole('button', { name: '配置', exact: true }).click()
    await drawer.locator('.form-item').filter({ hasText: '机器人 ID' }).locator('input').first().fill('demo')
    await drawer.locator('input[type=password]').first().fill('fixture')
    await next.click()
    await expect(drawer.locator('.drive-tags')).toContainText('观测报告')
    await next.click()
    const sync_schedule = '0 0 15 * * *'
    await api('PATCH', path + '/sync-settings', { sync_schedule })
    await save.click()
    await expect(page.getByText('数据源已更新，请刷新后重试')).toBeVisible()
    expect((await api('GET', path)).sync_schedule).toBe(sync_schedule)
  } finally {
    await api('DELETE', '/knowledge-bases/' + kb.id, undefined, [200, 202])
  }
})

async function checkDrivePicker(page, drawer, id) {
  const path = '**/api/v1/datasource/' + id
  await page.route(path + '/credentials', route => route.fulfill({ json: { success: true } }))
  const file = { external_id: 'file:a', name: '观测报告' }
  const folder = { external_id: 'folder:one', name: '观测站', has_children: true }
  let repeats = 0
  await page.route(path + '/resources?*', route => {
    const params = new URL(route.request().url()).searchParams
    if (!params.get('parent_id')) return route.fulfill({ json: { resources: [folder] } })
    switch (params.get('cursor')) {
      case null: return route.fulfill({ json: { resources: [], next_cursor: 'second' } })
      case 'second': return route.fulfill({ json: { resources: [file], next_cursor: 'third' } })
      case 'third': return route.fulfill({ json: { resources: [file, { external_id: 'file:b', name: '水位记录' }], next_cursor: 'end' } })
      default: return route.fulfill({ json: { resources: [], next_cursor: repeats++ ? '' : 'end' } })
    }
  })
  await drawer.locator('.form-item').filter({ hasText: '机器人 ID' }).locator('input').first().fill('demo')
  await drawer.locator('input[type=password]').first().fill('fixture')
  await page.locator('.setting-drawer__footer-right:visible').last().getByRole('button', { name: '下一步' }).click()
  const picker = page.locator('.drive-picker:visible')
  await picker.getByTitle('观测站').click()
  await picker.getByTitle('观测报告').click()
  await expect(picker.locator('.drive-tags')).toContainText('观测报告')
  const more = picker.locator('.drive-status button')
  await more.click()
  await expect(picker.locator('.drive-row')).toHaveCount(2)
  await more.click()
  await expect(more).toContainText('重试')
  await more.click()
  await expect(more).toHaveCount(0)
  expect(repeats).toBe(2)
  await picker.locator('nav button').first().click()
  await expect(picker.getByTitle('观测站')).toBeVisible()
  await expect(picker.locator('.drive-tags')).toContainText('观测报告')
}
