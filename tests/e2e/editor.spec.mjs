import { test, expect } from '@playwright/test'
import { channel, login, origin, user, unique } from './client.mjs'

async function openSettings(page, section) {
  await page.goto(origin + '/login')
  await page.getByPlaceholder('输入邮箱地址').fill(user.email)
  await page.getByPlaceholder('输入密码').fill(user.password)
  await page.locator('input[type=password]').press('Enter')
  await page.waitForURL('**/platform/**')
  const skip = page.getByText('跳过引导')
  await page.addLocatorHandler(skip, async () => skip.click())
  await page.goto(origin + '/platform/settings?section=' + section)
}

test('模型卡片六语操作名称、键盘菜单和取消删除', async ({ page }) => {
  test.setTimeout(90000)
  const api = await login()
  const source = await channel(api, 'accessible')
  const name = unique('keyboard')
  await page.addInitScript(() => {
    localStorage.setItem('wekbgo:new-user-guide-done:v1', '1')
    localStorage.setItem('wekbgo:contextual-guide-model-setup:v1', '1')
  })
  const { data: model } = await api('POST', '/models', { name, type: 'KnowledgeQA', channel_id: source.id }, 201)
  await openSettings(page, 'models')
  const card = page.locator('.model-card').filter({ hasText: name })
  for (const [locale, more, remove, cancel, copy] of [
    ['zh-CN', '更多操作', '删除', '取消', '复制'],
    ['zh-TW', '更多操作', '刪除', '取消', '複製'],
    ['en-US', 'More actions', 'Delete', 'Cancel', 'Copy'],
    ['ko-KR', '추가 작업', '삭제', '취소', '복사'],
    ['ja-JP', 'その他の操作', '削除', 'キャンセル', 'コピー'],
    ['ru-RU', 'Другие действия', 'Удалить', 'Отмена', 'Копировать'],
  ]) {
    await page.evaluate(lang => localStorage.setItem('locale', lang), locale)
    await page.reload()
    const action = label => card.getByRole('button', { name: label, exact: true })
    await expect(action(more)).toBeVisible({ timeout: 10000 })
    await action(more).press('Enter')
    await expect(action(more)).toBeFocused()
    await expect(page.getByText(copy, { exact: true })).toBeVisible()
    await action(more).press('Enter')
    await action(remove).press('Enter')
    const close = page.getByRole('button', { name: cancel, exact: true })
    await expect(close).toBeVisible()
    await close.press('Enter')
    await expect(close).toBeHidden()
    await expect(card).toBeVisible()
    expect((await api('GET', source.path + '/models')).data.models.map(row => row.id)).toEqual([model.id])
  }
})

test('视觉模型慢响应、连接超时和重新测试', async ({ page }) => {
  test.setTimeout(150000)
  const source = await channel(await login(), 'ui-vision')
  await openSettings(page, 'models')
  await page.locator('.model-header-action[data-guide=settings-add-model]').click()
  await page.getByRole('radio', { name: '视觉' }).click()
  await page.locator('.setting-drawer__body:visible .t-select').first().click()
  await page.locator('.t-select-option:visible').filter({ hasText: source.name }).click()
  const name = page.locator('.setting-drawer__section:visible').filter({ has: page.locator('h4', { hasText: '模型名称' }) }).locator('input').first()
  const button = page.getByRole('button', { name: '测试连接', exact: true })
  for (const mode of ['slow', 'timeout', 'ok']) {
    await name.fill('probe-image-' + mode)
    const pending = page.waitForResponse(r => r.url().endsWith('/initialization/remote/check'), { timeout: 70000 })
    await button.click()
    const result = await pending
    expect(result.request().postDataJSON().vision).toBe(true)
    expect((await result.json()).data.available).toBe(mode !== 'timeout')
    await expect(button).toBeEnabled()
    if (mode === 'timeout') await expect(page.getByText('连接超时，请检查网络连接')).toBeVisible()
    else await expect(page.locator('.connection-status.success')).toBeVisible()
  }
})

test('浏览器编辑渠道、保存模型、复制到其他渠道、自动识别向量维度', async ({ page }) => {
  page.setDefaultTimeout(7000)
  const api = await login()
  const a = await channel(api, 'ui-source')
  const b = await channel(api, 'ui-target')
  const name = unique('ui-chat')
  const button = name => page.getByRole('button', { name, exact: true })
  const save = page.locator('.setting-drawer__footer-right:visible button').last()
  const select = async target => {
    await page.locator('.setting-drawer__body:visible .t-select').first().click()
    await page.locator('.t-select-option:visible').filter({ hasText: target }).click()
  }
  const submit = async (method, path) => {
    const response = page.waitForResponse(r => r.request().method() === method && r.url().endsWith('/api/v1' + path))
    await save.click()
    expect((await response).ok()).toBe(true)
    await expect(save).toBeHidden()
  }
  await openSettings(page, 'model-channels')
  await page.locator('.channel-card').filter({ hasText: a.name }).getByText('编辑').click()
  await expect(page.locator('.setting-drawer__body:visible input[type=password]').first()).toHaveValue('')
  await button('测试已保存的连接').click()
  await expect(page.getByText(/连接成功|连接正常/).first()).toBeVisible()
  await submit('PUT', a.path)
  await page.goto(origin + '/platform/settings?section=models')
  const add = page.locator('.model-header-action[data-guide=settings-add-model]')
  await add.click()
  await select(a.name)
  const modelInput = page.locator('.setting-drawer__section:visible').filter({ has: page.locator('h4', { hasText: '模型名称' }) }).locator('input').first()
  await modelInput.fill(name)
  await button('测试连接').click()
  await expect(page.getByText(/连接成功|连接正常/).first()).toBeVisible()
  await submit('POST', '/models')
  const card = page.locator('.model-card').filter({ hasText: name })
  await card.locator('.model-card__more').click()
  await page.getByText('复制', { exact: true }).click()
  await expect(modelInput).toHaveValue(name)
  await save.click()
  await expect(page.getByText(/请选择其他渠道或修改模型名称/).first()).toBeVisible()
  await select(b.name)
  await submit('POST', '/models')
  await page.reload()
  await expect(card).toHaveCount(2, { timeout: 15000 })
  await add.click()
  await page.getByRole('radio', { name: 'Embedding' }).click()
  await select(a.name)
  await modelInput.fill('native')
  await modelInput.blur()
  const probe = page.waitForResponse(r => r.url().endsWith('/embedding/test'))
  await button('测试连接').click()
  expect((await (await probe).json()).data.dimension).toBe(768)
  await submit('POST', '/models')
  const rows = (await api('GET', a.path + '/models')).data.models
  expect(rows.find(m => m.name === 'native').parameters.embedding_parameters.dimension).toBe(768)
  expect(rows.find(m => m.name === name).display_name || '').toBe('')
  expect((await api('GET', b.path + '/models')).data.models[0].name).toBe(name)
})
