import { test as base, expect } from '@playwright/test'
import { readFile } from 'node:fs/promises'
import { channel, login, origin, unique, user } from './client.mjs'

const test = base.extend({
  library: async ({ page }, use) => {
    page.setDefaultTimeout(9000)
    page.setDefaultNavigationTimeout(30000)
    const api = await login()
    const source = await channel(api, 'browser')
    const { data: embedding } = await api('POST', '/models', {
      name: 'native', type: 'Embedding', channel_id: source.id,
      parameters: { embedding_parameters: { dimension: 768 } },
    }, 201)
    const { data: summary } = await api('POST', '/models', {
      name: 'chat', type: 'KnowledgeQA', channel_id: source.id,
    }, 201)
    const { data: kb } = await api('POST', '/knowledge-bases', {
      name: unique('资料库'), type: test.info().tags.includes('@faq') ? 'faq' : 'document',
      embedding_model_id: embedding.id, summary_model_id: summary.id,
      chunking_config: { chunk_size: 512, chunk_overlap: 80 },
    }, 201)
    const path = '/knowledge-bases/' + kb.id
    try {
      await page.addInitScript(() => {
        localStorage.setItem('wekbgo:new-user-guide-done:v1', '1')
        localStorage.setItem('wekbgo:contextual-guide-kb-detail:v1', '1')
      })
      await page.goto(origin + '/login')
      await page.getByPlaceholder('输入邮箱地址').fill(user.email)
      await page.getByPlaceholder('输入密码').fill(user.password)
      await page.locator('input[type=password]').press('Enter')
      await page.waitForURL('**/platform/**')

      const open = async (grid = false) => {
        await page.goto(origin + '/platform' + path)
        if (grid) await page.locator('.doc-view-toggle-btn').first().click()
      }
      const draft = async (title, content = '初稿', folder) => {
        const { data } = await api('POST', path + '/knowledge/manual', { title, content, status: 'draft' })
        if (folder) await api('POST', '/knowledge/folder', { kb_id: kb.id, knowledge_ids: [data.id], folder_path: folder })
        return data
      }
      await use({ api, path, open, draft })
    } finally {
      await api('DELETE', path, undefined, [200, 202])
    }
  },
})

async function capture(page, name) {
  await page.screenshot({ path: test.info().outputPath(name + '.png'), animations: 'disabled' })
}

async function menu(page, name) {
  const card = page.locator('.knowledge-card').filter({ hasText: name })
  await card.hover()
  await card.locator('.more-wrap').click()
  const popup = page.locator('.card-menu:visible')
  await expect(popup).toBeVisible()
  return popup
}

test('目录内搜索只匹配子树，列表换位时关闭文档菜单', async ({ page, library }) => {
  const { draft, path, open } = library
  await draft('培训手册', '春季', '资料_%/子目录')
  await draft('培训计划', '夏季', '资料_%')
  await draft('培训记录', '秋季', '资料_X')
  await open(true)
  await page.locator('.kb-folder-row__label').filter({ hasText: '资料_%' }).click()
  const titles = page.locator('.card-content-title')
  await expect(titles).toHaveText(['培训计划'])
  const search = page.locator('.doc-search-input input')
  await search.fill('培训')
  await expect(page.locator('.doc-folder-path__count')).toHaveText('匹配 2 个文档')
  await expect(titles).toHaveCount(2)
  const [first, second] = await titles.allTextContents()
  const started = Promise.withResolvers()
  const release = Promise.withResolvers()
  await page.route('**' + path + '/knowledge?*', async route => {
    started.resolve()
    await release.promise
    await route.continue()
  })
  await search.fill(second)
  await started.promise
  try {
    await menu(page, first)
  } finally {
    release.resolve()
  }
  await expect(titles).toHaveText([second])
  await expect(page.locator('.card-menu:visible')).toHaveCount(0)
  await expect(page.locator('.active-more')).toHaveCount(0)
  await expect(page.locator('.card-menu')).toHaveCount(0)
  await menu(page, second)
  await page.locator('.doc-batch-toggle').click()
  await expect(page.locator('.knowledge-card.batch-mode')).toHaveCount(1)
  await expect(page.locator('.card-menu:visible')).toHaveCount(0)
  await capture(page, 'subtree')
})

test('删除尚未保存的选中标签后保留已用标签', async ({ page, library }) => {
  const { api, path, draft, open } = library
  const doc = await draft('标签示例')
  const tag = async name => (await api('POST', path + '/tags', { name }, [200, 201])).data
  const used = await tag('已归档')
  const unused = await tag('待分类')
  await api('PUT', '/knowledge/tags', { updates: { [doc.id]: [used.id] } })
  await open(true)
  await page.locator('.card-tag-chip').click()
  const row = name => page.locator('.tag-picker-row').filter({ hasText: name })
  await row(used.name).hover()
  await row(used.name).locator('.tag-picker-more').click()
  await expect(page.locator('.tag-picker-menu:visible').getByText('删除')).toBeDisabled()
  await row(used.name).locator('.tag-picker-more').click()
  await row(unused.name).getByText(unused.name).click()
  const footer = page.locator('.tag-popover-footer')
  await expect(footer).toContainText('已选 2 个标签')
  await row(unused.name).hover()
  const remove = async () => {
    const more = row(unused.name).locator('.tag-picker-more')
    await expect(more).toBeEnabled()
    if (await more.getAttribute('aria-expanded') !== 'true') await more.click()
    await page.locator('.tag-picker-delete:visible').click()
    const confirm = page.locator('.t-popconfirm:visible').getByRole('button', { name: '删除' })
    const [deleted] = await Promise.all([
      page.waitForResponse(r => r.request().method() === 'DELETE' && r.url().endsWith('/tags/' + unused.id)),
      confirm.click(),
    ])
    await expect(confirm).toBeHidden()
    return deleted.status()
  }
  await page.route('**/tags/' + unused.id, route => route.fulfill({ status: 409, json: { message: '标签已更新' } }), { times: 1 })
  expect(await remove()).toBe(409)
  await expect(row(unused.name)).toBeVisible()
  await expect(footer).toContainText('已选 2 个标签')
  expect(await remove()).toBe(200)
  await expect(row(unused.name)).toHaveCount(0)
  await expect(footer).toContainText('已选 1 个标签')
  await capture(page, 'tags')
  await footer.getByText('确认').click()
  await expect(page.locator('.card-tag-chip')).toHaveText(used.name)
})

test('跨行草稿按浏览器选区加粗，保留一次 Markdown 后缀', async ({ page, library }) => {
  const { open, draft, api } = library
  const raw = '甲\r乙\r\n第三行'
  const doc = await draft('操作手册.md', raw)
  await open(true)
  await (await menu(page, '操作手册')).getByText('编辑文档').click()
  const input = page.locator('.editor-textarea')
  await expect(input).toHaveValue('甲\n乙\n第三行')
  await expect(page.locator('.manual-editor-footer-count')).toHaveText('7 字 · 3 行')
  await expect.poll(() => input.evaluate(el => [el.selectionStart, el.selectionEnd])).toEqual([7, 7])
  await page.locator('#manual-editor-title input').fill('改名手册')
  const saveDraft = () => page.waitForResponse(r => r.url().endsWith('/knowledge/manual/' + doc.id) && r.request().method() === 'PUT')
  const renamed = saveDraft()
  await page.getByRole('button', { name: '暂存草稿' }).click()
  expect((await renamed).request().postDataJSON().content).toBe(raw)
  await expect(input).toBeHidden()
  await (await menu(page, '改名手册')).getByText('编辑文档').click()
  await expect(input).toHaveValue('甲\n乙\n第三行')
  await input.focus()
  await input.press('Control+End')
  await input.press('Shift+Home')
  await input.press('Control+b')
  await expect(input).toHaveValue('甲\n乙\n**第三行**')
  await expect.poll(() => input.evaluate(el => el.value.slice(el.selectionStart, el.selectionEnd))).toBe('第三行')
  await capture(page, 'draft')
  const saved = saveDraft()
  await page.getByRole('button', { name: '暂存草稿' }).click()
  expect((await saved).request().postDataJSON().content).toBe('甲\n乙\n**第三行**')
  const { data } = await api('GET', '/knowledge/' + doc.id)
  expect(data.file_name).toBe('改名手册.md')
})

async function ready(api, id) {
  let data
  await expect.poll(async () => {
    data = (await api('GET', '/knowledge/' + id)).data
    return data.parse_status
  }, { timeout: 25000 }).toBe('completed')
  return data
}

test('上传修改分块、重建时恢复继承并预览中文 TXT', async ({ page, library }) => {
  const { api, path, open } = library
  await open(true)
  const name = '命令.TXT'
  await page.locator('.doc-filter-actions input[type=file]').first().setInputFiles({
    name, mimeType: 'text/plain', buffer: Buffer.from('43656e744f53b3a3d3c3c3fcc1ee0d0a', 'hex'),
  })
  const modal = page.locator('.upload-confirm-modal')
  const chunking = modal.locator('.nav-item').filter({ hasText: '分块设置' })
  const field = label => modal.locator('.setting-row').filter({ has: page.getByText(label, { exact: true }) }).locator('input').first()
  const submit = modal.locator('.modal-footer button').last()
  await chunking.click()
  const size = field('分块大小')
  const initial = await size.inputValue()
  await size.fill('401')
  await size.blur()
  await field('分块重叠').fill('0')
  await field('分块重叠').blur()
  await capture(page, 'upload')
  const upload = page.waitForResponse(r => r.url().includes(path + '/knowledge/file') && r.request().method() === 'POST')
  await submit.click()
  const { data: doc } = await (await upload).json()
  expect((await ready(api, doc.id)).metadata.process_overrides.chunking_config).toMatchObject({ chunk_size: 401, chunk_overlap: 0 })
  await page.reload()
  await (await menu(page, '命令')).getByText('重建知识').click()
  await page.locator('.t-popconfirm:visible').getByRole('button', { name: '确认' }).click()
  await chunking.click()
  await expect(size).toHaveValue('401')
  await modal.getByText('恢复知识库默认设置').click()
  await expect(size).toHaveValue(initial)
  const reparse = page.waitForResponse(r => r.url().endsWith('/knowledge/' + doc.id + '/reparse'))
  await submit.click()
  expect((await reparse).ok()).toBeTruthy()
  expect((await ready(api, doc.id)).metadata?.process_overrides?.chunking_config).toBeUndefined()
  await page.reload()
  await page.locator('.card-content-title').click()
  await expect(page.locator('.preview-text .hljs')).toHaveText('CentOS常用命令')
  await capture(page, 'txt')
})

test('打开原件前不加载，预览 DOCX 和 Markdown 代码与图表', async ({ page, library }) => {
  const { api, path, open } = library
  const docx = await readFile(new URL('../../docreader/tests/fixtures/issue_2634_vertical_merge.docx', import.meta.url))
  const markdown = '~~~js\nconst value = 42\n~~~\n\n~~~mermaid\nflowchart LR\nA[起点] --> B[终点]\n~~~'
  for (const [name, data] of [['样表.docx', docx], ['流程.md', markdown]]) {
    const form = new FormData()
    form.append('file', new File([data], name))
    form.append('process_config', JSON.stringify({ summary_enabled: false }))
    await api('POST', path + '/knowledge/file', form)
  }
  const previews = []
  page.on('request', request => {
    if (request.url().endsWith('/preview')) previews.push(request.url())
  })
  await open(true)
  const doc = page.locator('.card-content-title').filter({ hasText: '样表' })
  await expect(doc).toBeVisible()
  expect(previews).toHaveLength(0)
  await doc.click()
  await expect(page.locator('.docx-container table').first()).toContainText('Q0101')
  await expect(page.locator('.docx-container iframe')).toHaveCount(0)
  await page.locator('.docx-container table').first().scrollIntoViewIfNeeded()
  await capture(page, 'docx')
  await page.reload()
  await page.locator('.card-content-title').filter({ hasText: '流程' }).click()
  await expect(page.locator('.preview-markdown .hljs-keyword').first()).toHaveText('const')
  const diagram = page.locator('.preview-markdown img.markdown-mermaid-diagram')
  await expect(diagram).toBeVisible({ timeout: 15000 })
  await expect(page.locator('.preview-markdown [data-preview-mermaid]')).toBeHidden()
  await diagram.scrollIntoViewIfNeeded()
  await capture(page, 'markdown')
})

test('链接附件显示为网页，来源筛选以 URL 查询', async ({ page, library }) => {
  const { draft, open, path } = library
  await draft('在线资料')
  // 合成链接附件，避免请求第三方网址。
  await page.route('**' + path + '/knowledge?*', async route => {
    if (new URL(route.request().url()).searchParams.has('source')) return route.continue()
    const response = await route.fetch()
    const body = await response.json()
    body.data[0].type = 'file_url'
    await route.fulfill({ response, json: body })
  })
  await open()
  await expect(page.locator('.row-source')).toHaveText('网页')
  await page.locator('.doc-filter-toggle[aria-controls="document-filters"]').click()
  await page.locator('.doc-filter-field').filter({ hasText: '来源' }).locator('.t-select').click()
  const filtered = page.waitForResponse(r => r.url().includes(path + '/knowledge?') && new URL(r.url()).searchParams.get('source') === 'url')
  await page.locator('.t-select-option:visible').filter({ hasText: 'URL 导入' }).click()
  expect((await (await filtered).json()).total).toBe(0)
  await expect(page.locator('.doc-folder-path__count')).toHaveText('匹配 0 个文档')
})

test('导入 FAQ 显示成功和重复跳过计数，保留停用和推荐设置', { tag: '@faq' }, async ({ page, library }) => {
  const { api, open, path } = library
  await open()
  const rows = [
    { standard_question: '开放时间？', answers: ['九点'], is_recommended: false, is_enabled: false },
    { standard_question: '办理地点？', answers: ['东门'] },
  ]
  const entries = path + '/faq/entries'
  const submit = async (replace = false) => {
    await page.locator('.faq-filter-bar__trailing').getByRole('button', { name: '新建', exact: true }).click()
    await page.getByText('导入 FAQ', { exact: true }).click()
    if (replace) {
      await page.getByText('替换现有条目', { exact: true }).click()
      page.once('dialog', dialog => dialog.accept())
    }
    await page.locator('.faq-import-modal input[type=file]').setInputFiles({
      name: '咨询.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(rows)),
    })
    await expect(page.locator('.preview-question')).toHaveText(rows.map(row => row.standard_question))
    const sent = page.waitForResponse(r => r.url().endsWith(entries) && r.request().method() === 'POST')
    await page.locator('.faq-import-footer button').last().click()
    expect((await sent).ok()).toBe(true)
    await expect(page.locator('.faq-import-modal')).toBeHidden()
    await page.locator('.faq-import-trigger').click({ timeout: 20000 })
    const result = page.locator('.faq-import-strip--result:visible')
    await expect(result).toContainText(replace ? '替换模式' : '追加模式')
    await expect(result.locator('.faq-import-strip__time')).toHaveText(/^20\d\d-\d\d-\d\d \d\d:\d\d$/)
    return result.locator('.faq-import-strip__text')
  }
  await expect(await submit()).toContainText('导入数据 2 · 成功 2')
  await expect(page.locator('.faq-question')).toHaveCount(2)
  const saved = (await api('GET', entries + '?page=1&page_size=20')).data.data
  expect(saved).toEqual(expect.arrayContaining([
    expect.objectContaining(rows[0]), expect.objectContaining({ ...rows[1], is_recommended: true }),
  ]))
  await page.locator('.faq-import-strip__close').click()
  await expect(await submit()).toContainText('导入数据 2 · 成功 2 · 合并更新 2')
  await page.locator('.faq-import-strip__close').click()
  await expect(await submit(true)).toContainText('导入数据 2 · 成功 0 · 跳过 2')
  await capture(page, 'faq')
})

test('FAQ 首页和次页失败后停止滚动补页，点击重试后保留已有条目', { tag: '@faq' }, async ({ page, library }) => {
  const { api, open, path } = library
  const entries = Array.from({ length: 23 }, (_, i) => ({ standard_question: '资料室第' + i + '排？', answers: [String(i)] }))
  const { data } = await api('POST', path + '/faq/entries', { entries, mode: 'append' })
  await expect.poll(async () => (await api('GET', '/faq/import/progress/' + data.task_id)).data.status,
    { timeout: 25000 }).toBe('completed')
  const requests = new Map()
  await page.route('**' + path + '/faq/entries?*', async route => {
    const params = new URL(route.request().url()).searchParams
    if (params.get('page_size') === '1') return route.continue()
    const number = params.get('page') || '1'
    requests.set(number, (requests.get(number) || 0) + 1)
    if (requests.get(number) === 1) {
      return route.fulfill({ status: 503, json: { message: '暂时无法加载' } })
    }
    await route.continue()
  })
  await open()
  const questions = page.locator('.faq-question')
  const retry = page.locator('.faq-load-more button')
  await expect(retry).toBeVisible()
  await expect(questions).toHaveCount(0)
  expect(requests.get('1')).toBe(1)
  await retry.click()
  await expect(questions).toHaveCount(20)
  expect(requests.get('1')).toBe(2)
  const list = page.locator('.faq-scroll-container')
  await list.evaluate(el => { el.scrollTop = el.scrollHeight })
  await expect(retry).toBeVisible()
  await list.dispatchEvent('scroll')
  await expect(questions).toHaveCount(20)
  await retry.scrollIntoViewIfNeeded()
  await capture(page, 'retry')
  expect(requests.get('2')).toBe(1)
  await retry.click()
  await expect(questions).toHaveCount(23)
  await expect(retry).toBeHidden()
  expect((await questions.allTextContents()).map(s => s.trim()).sort()).toEqual(entries.map(row => row.standard_question).sort())
  expect(requests.get('2')).toBe(2)
})
