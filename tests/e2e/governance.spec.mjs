import { test, expect } from '@playwright/test'
import { channel, login, origin } from './client.mjs'
import { signIn } from './wiki-fixture.mjs'

test('管理员更新模型策略，旧版本写入返回冲突', async () => {
  const api = await login()
  const path = '/model-governance/policy'
  const { data: original } = await api('GET', path)
  const change = { ...original, cooldown_seconds: original.cooldown_seconds === 60 ? 61 : 60 }
  const { data: saved } = await api('PUT', path, change)
  try {
    expect(saved.revision).toBe(original.revision + 1)
    await api('PUT', path, original, 409)
    expect((await api('GET', path)).data).toMatchObject(saved)
  } finally {
    await api('PUT', path, { ...original, revision: saved.revision })
  }
})

test('模型连接测试按实际渠道和请求记录用量', async () => {
  const api = await login()
  const target = await channel(api, 'governance')
  try {
    const { data } = await api('POST', '/initialization/remote/check', {
      channelId: target.id, modelName: 'compat',
    })
    expect(data.available).toBe(true)
    const path = '/model-governance/usage'
    const { data: report } = await api('GET', path)
    const attempts = report.recent.filter(row => row.channel_id === target.id)
    expect(attempts.length).toBeGreaterThan(0)
    expect(new Set(attempts.map(row => row.id)).size).toBe(attempts.length)
    for (const row of attempts) {
      expect(row).toMatchObject({ model_name: 'compat', source: 'probe' })
      expect(row.status).not.toBe('pending')
    }
    await api('GET', path + '?limit=101', undefined, 400)
    await api('GET', path + '?start=2026-01-01&end=2026-04-03')
    await api('GET', path + '?start=2026-01-01&end=2026-04-04', undefined, 400)
  } finally {
    await api('DELETE', target.path)
  }
})

test('浏览器查看用量、近期请求和策略，版本冲突后刷新', async ({ page }, info) => {
  const api = await login()
  const path = '/model-governance/policy'
  await signIn(page)
  await page.goto(origin + '/platform/settings?section=models')
  await page.locator('.model-header-actions .model-header-action').first().click()
  const drawer = page.locator('.setting-drawer__body:visible').last()
  await expect(drawer.locator('.report table').first()).toBeVisible()
  const tabs = drawer.locator('.t-tabs__nav-item')
  await tabs.nth(1).click()
  await expect(drawer.locator('.report tbody tr').first()).toBeVisible()
  await tabs.nth(2).click()
  const cooldown = drawer.locator('.fallbacks input').last()
  await expect(cooldown).toBeVisible()
  const { data: initial } = await api('GET', path)
  const next = initial.cooldown_seconds === 62 ? 63 : 62
  await cooldown.fill(String(next))
  await cooldown.blur()
  const { data: saved } = await api('PUT', path, initial)
  const save = page.locator('.setting-drawer__footer-right:visible button').last()
  await save.click()
  await expect(drawer.locator('.controls [role=alert]')).toBeVisible()
  await expect(cooldown).toHaveValue(String(next))
  await expect(save).toBeDisabled()
  await drawer.locator('.controls button').click()
  await expect(cooldown).toHaveValue(String(saved.cooldown_seconds))
  await page.screenshot({ path: info.outputPath('wiki-policy.png') })
})
