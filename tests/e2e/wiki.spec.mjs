import { test, expect } from '@playwright/test'
import { mockOrigin } from './client.mjs'
import { signIn, wikiFixture } from './wiki-fixture.mjs'

test('Wiki 来源、关联页面、搜索、图谱和版本冲突', async () => {
  const { api, path, doc, source, target } = await wikiFixture()
  const linked = await api('GET', path + '/pages?source_ref=' + doc.id)
  expect(linked.pages.map(item => item.slug)).toEqual([source.slug])
  const search = await api('GET', path + '/search?q=' + encodeURIComponent('验潮站'))
  expect(search.pages.map(item => item.slug)).toContain(source.slug)
  const filter = async query => (await api('GET', path + '/pages?query=' + encodeURIComponent(query))).pages.map(p => p.slug)
  await api('PUT', path + '/pages/' + target.slug, {
    title: target.title, content: target.content, version: target.version, aliases: ['水位_%'],
  })
  expect(await filter('潮汐 水位')).toEqual([target.slug])
  expect(await filter('潮汐 水位 海拔')).toEqual([])
  for (const query of ['%', '_']) expect(await filter(query)).toEqual([target.slug])
  const graph = await api('GET', path + '/graph?mode=ego&center=' + source.slug)
  expect(graph.nodes.map(item => item.slug)).toEqual(expect.arrayContaining([source.slug, target.slug]))
  expect(graph.edges.length).toBeGreaterThan(0)
  const page = path + '/pages/' + source.slug
  const update = { title: source.title, content: source.content + '新版本', version: source.version }
  await api('PUT', page, update)
  await api('PUT', page, update, 409)
  expect((await api('GET', page)).content).toBe(update.content)
  const { data } = await api('GET', path + '/documents')
  expect(data.documents).toEqual(expect.arrayContaining([expect.objectContaining({
    knowledge_id: doc.id, wiki_status: 'not_started', can_retry: false,
  })]))
  await api('POST', path + '/documents/retry', { knowledge_ids: [doc.id] }, 409)
})

test('Wiki 连续搜索和切页保留最新结果，返回索引跳过未完成的页面', async ({ page }) => {
  test.setTimeout(90000)
  const { browser, path, source, target } = await wikiFixture()
  await signIn(page)
  await page.goto(browser)
  const index = page.locator('.wiki-index-body')
  await expect(index).toBeVisible()
  const search = page.locator('.wiki-sidebar-header input').first()
  const titles = page.locator('.wiki-sidebar .wiki-page-item-title:visible')
  const submit = async value => {
    await search.fill(value)
    await search.press('Enter')
  }
  const delayResponse = async pattern => {
    const ready = Promise.withResolvers()
    const release = Promise.withResolvers()
    await page.route(pattern, async route => {
      const response = await route.fetch()
      ready.resolve()
      await release.promise
      await route.fulfill({ response })
    }, { times: 1 })
    return {
      ready: ready.promise,
      finish: async () => {
        const finished = page.waitForEvent('requestfinished', req => pattern(new URL(req.url())))
        release.resolve()
        await finished
      },
    }
  }
  const slowSearch = await delayResponse(url => url.pathname.endsWith(path + '/search') && url.searchParams.get('q') === source.title)
  await submit(source.title)
  await slowSearch.ready
  await submit('观察记录')
  await expect(titles).toHaveText([target.title])
  await slowSearch.finish()
  await expect(titles).toHaveText([target.title])
  await submit('潮')
  await expect(titles).toHaveCount(2)
  const slowPage = await delayResponse(url => url.pathname.endsWith(path + '/pages/' + source.slug))
  await titles.filter({ hasText: source.title }).click()
  await slowPage.ready
  await titles.filter({ hasText: target.title }).click()
  const reader = page.locator('.wiki-reader-body:visible').first()
  await expect(reader).toContainText('观察记录')
  await slowPage.finish()
  await expect(reader).toContainText('观察记录')
  await page.locator('.wiki-nav-back').click()
  await expect(index).toBeVisible()
})

test('Wiki 浏览器阅读、冲突保留草稿、覆盖保存和图谱定位', async ({ page }, info) => {
  test.setTimeout(120000)
  const { api, browser, path, source, target, doc } = await wikiFixture()
  await signIn(page)
  await page.goto(browser)
  const search = page.locator('.wiki-sidebar-header input').first()
  await search.fill(source.title)
  await page.locator('.wiki-page-item-title').filter({ hasText: source.title }).first().click()
  const reader = page.locator('.wiki-reader-body:visible').first()
  await expect(reader).toContainText('沿岸站点')
  await expect(page.locator('.wiki-reader-footer-value')).toContainText([doc.title.replace(/\.md$/, '')])
  await reader.getByText(target.title).first().click()
  await expect(reader).toContainText('观察记录')
  await page.locator('.wiki-sidebar .wiki-page-item-title').filter({ hasText: source.title }).first().click()
  await expect(reader).toContainText('沿岸站点')
  const actions = page.locator('.wiki-reader-actions')
  await actions.locator('button').first().click()
  const body = page.locator('.wiki-edit-field--content textarea')
  const draft = source.content + '本地草稿。'
  await body.fill(draft)
  const pathToPage = path + '/pages/' + source.slug
  await api('PUT', pathToPage, { title: source.title, content: source.content + '另一版本。', version: source.version })
  await actions.locator('button').first().click()
  await expect(page.locator('.wiki-page-editor-conflict')).toBeVisible()
  await expect(body).toHaveValue(draft)
  await page.locator('.wiki-page-editor-conflict-actions .t-link').last().click()
  await expect(reader).toContainText('本地草稿。')
  expect((await api('GET', pathToPage)).content).toBe(draft)
  await page.screenshot({ path: info.outputPath('wiki-reader.png') })
  await actions.locator('button').nth(2).click()
  await expect(page.locator('.wiki-graph-canvas svg').first()).toBeVisible()
  await expect(page.locator('.wiki-graph-canvas')).toContainText(target.title)
  const graphInput = page.locator('.graph-search-select input:visible').first()
  const options = page.locator('.t-select-option:visible')
  await graphInput.click()
  await expect(options.filter({ hasText: source.title })).toBeVisible()
  for (const keyword of ['观察记录', '不存在的站点编号']) {
    const response = page.waitForResponse(r => r.url().includes(path + '/search?') && new URL(r.url()).searchParams.get('q') === keyword, { timeout: 10000 })
    await graphInput.fill(keyword)
    expect((await response).ok()).toBeTruthy()
    if (keyword === '观察记录') await expect(options).toHaveText([target.title])
    else await expect(options).toHaveCount(0)
    await graphInput.fill('')
    await expect(options.filter({ hasText: source.title })).toBeVisible()
  }
  await graphInput.press('Escape')
  await page.locator('.graph-legend-toggle').last().click()
  await expect(page.locator('.wiki-graph-legend.expanded')).toBeVisible()
  await page.locator('.graph-legend-toggle').last().click()
  const node = slug => page.locator(`[data-graph-node="${slug}"]`)
  for (const { slug } of [source, target]) await expect(node(slug)).toBeInViewport({ ratio: 1 })
  await node(target.slug).locator('.node-circle').click()
  await expect(page.locator('.t-drawer:visible .wiki-reader-body')).toContainText('观察记录')
  await page.screenshot({ path: info.outputPath('wiki-graph.png') })
})

test('Wiki 自动任务独立于文档解析，文档结果可展开关联页面', async ({ page }, info) => {
  test.setTimeout(180000)
  const { api, browser, path, source, doc, provider } = await wikiFixture(true)
  const current = async () => (await api('GET', path + '/documents')).data.documents.find(row => row.knowledge_id === doc.id)
  await expect.poll(async () => (await current())?.parse_status, { timeout: 45000 }).toMatch(/^(finalizing|completed)$/)
  await signIn(page)
  await page.goto(browser)
  await page.locator('.wiki-sidebar .wiki-document-button').click()
  const row = page.locator('.t-drawer:visible article').filter({ hasText: doc.title.replace(/\.md$/, '') })
  await expect(row).toBeVisible()
  await row.locator('.t-link').first().click()
  await expect(row.locator('section')).toContainText(source.title)
  await page.screenshot({ path: info.outputPath('wiki-documents.png') })
  await row.locator('section .t-link').filter({ hasText: source.title }).click()
  await expect(page.locator('.wiki-reader-body:visible').first()).toContainText('沿岸站点')
  // The default fixture returns plain text for JSON extraction. The document
  // must remain readable once the Wiki's bounded generation budget runs out.
  const polling = { timeout: 90000, intervals: [1000, 2000, 4000] }
  await expect.poll(async () => (await current())?.can_retry, polling).toBe(true)
  const latest = await current()
  expect(latest).toMatchObject({ attempts: 3, parse_status: 'completed', wiki_status: 'failed', reported_calls: 0 })
  expect(latest.model_calls).toBeGreaterThan(0)
  await api('PUT', provider.path, { base_url: mockOrigin + '/wiki/v1' })
  await page.locator('.wiki-sidebar .wiki-document-button').click()
  await expect(row.locator('dd.failed')).toBeVisible()
  const retry = page.waitForResponse(r => r.url().endsWith('/documents/retry') && r.request().method() === 'POST')
  await row.locator('header button').click()
  expect((await retry).status()).toBe(200)
  await expect.poll(async () => (await current())?.wiki_status, polling).toBe('completed')
  const recovered = await current()
  expect(recovered.model_calls).toBeGreaterThan(latest.model_calls)
  expect(recovered.reported_calls).toBeGreaterThan(0)
  expect(recovered.tokens).toBe(recovered.reported_calls * 15)
  expect(recovered.pages_done).toBeGreaterThan(0)
  const pages = await api('GET', path + '/pages?source_ref=' + doc.id)
  expect(pages.pages.some(item => item.page_type === 'summary')).toBe(true)
})
