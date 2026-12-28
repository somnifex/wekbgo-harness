import { createRequire } from 'node:module'
import { once } from 'node:events'
import { basename, join } from 'node:path'
import { readFile, writeFile, mkdir } from 'node:fs/promises'
import assert from 'node:assert/strict'
import pkg from '../package.json' with { type: 'json' }

const { chromium } = createRequire(import.meta.url)('playwright-core')

// 临时宿主的入口只在进程内传给浏览器，不写入日志或截图。
function openHost(server, page) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('等待 Web 宿主超时')), 30000)
    let log = '', opened = false
    function collect(chunk) {
      if (opened) return
      log += chunk.toString()
      const entry = log.match(/http:\/\/127\.0\.0\.1:\d+\/\S*token=\S+(?=\s)/i)
      if (!entry) return
      opened = true
      clearTimeout(timer)
      page.goto(entry[0]).then(resolve, () => reject(new Error('打开 Web 客户端失败')))
    }
    server.stdout.on('data', collect)
    server.stderr.on('data', collect)
    server.once('exit', () => { clearTimeout(timer); reject(new Error('Web 宿主已退出')) })
  })
}

export async function webSmoke(server, dir) {
  let browser
  try {
    browser = await chromium.launch({ channel: 'chrome', headless: true })
    const context = await browser.newContext({ locale: 'zh-CN', viewport: { width: 1280, height: 880 } })
    const page = await context.newPage()
    page.setDefaultTimeout(15000)
    const click = name => page.getByText(name, { exact: true }).first().click()
    const configure = () => page.getByRole('button', { name: '配置 wekbgo-harness' }).click()
    let cancelLayout = false
    page.on('dialog', dialog => cancelLayout && dialog.message().includes('检测布局服务') ? dialog.dismiss() : dialog.accept())
    await page.addInitScript(() => { globalThis.__DSH_DIRECTORY_PICKER__ = { pick: async () => null } })
    await openHost(server, page)
    await click('继续')
    await page.getByText('开始使用', { exact: true }).waitFor()
    await page.keyboard.press('Escape')
    const workspace = page.locator('.wk-panel')
    const capture = async name => {
      if (process.env.WEKBGO_SCREENSHOTS) await page.screenshot({ path: join(process.env.WEKBGO_SCREENSHOTS, name + '.png') })
    }
    const openWorkspace = async () => {
      const entry = page.getByText('WeKBGo 知识库', { exact: true }).first()
      if (!await entry.isVisible()) await click('更多')
      await entry.click()
      await workspace.waitFor()
    }
    try {
      const chatButton = page.locator('.wk-chat .wk-trigger').first()
      await chatButton.waitFor()
      assert.equal(await chatButton.getAttribute('aria-label'), '选择知识库 · 未选择知识库')
      await openWorkspace()
      const action = name => workspace.getByRole('button', { name, exact: true }).click()
      const current = async () => (await (await page.request.post(new URL('/api/wekbgo-harness', page.url()).href, { data: { op: 'status' } })).json()).instance
      const initial = await current()
      assert.ok(initial)
      await action('打开 WeKnowledge')
      await workspace.getByText('暂无结果').waitFor()
      await action('知识库')
      await action('收藏 WeKnowledge')
      await workspace.locator('button[aria-label="收藏 WeKnowledge"][aria-pressed=true]').waitFor()
      assert.equal(await current(), initial)
      await action('新建知识库')
      const dialog = workspace.getByRole('dialog')
      await dialog.getByLabel('知识库名称').fill('工程手册')
      await dialog.getByLabel('描述').fill('开发规范、设计文档与部署流程')
      await dialog.getByLabel('知识库目录').fill(join(dir, 'WeKnowledge', '子库'))
      await action('创建并打开')
      await dialog.getByText('知识库目录不能互相包含').waitFor()
      const second = join(dir, 'manuals')
      await mkdir(second)
      await writeFile(join(second, '设备手册.md'), '# 设备手册\n离心泵检修说明')
      await dialog.getByLabel('知识库目录').fill(second)
      await action('创建并打开')
      await workspace.locator('.kb-manager').waitFor()
      assert.notEqual(await current(), initial)
      await workspace.getByText('设备手册', { exact: true }).waitFor()
      await action('网格')
      await capture('documents')
      await workspace.getByText('设备手册', { exact: true }).click()
      await workspace.locator('pre').filter({ hasText: '离心泵' }).waitFor()
      await action('返回')
      await action('知识库设置')
      await dialog.getByText('WeKBGo-Harness v' + pkg.version, { exact: true }).waitFor()
      assert.equal(await dialog.getByRole('checkbox', { name: 'Windows 兼容模式', exact: true }).isChecked(), false)
      await action('混合检索')
      await dialog.locator('[name=embeddingProvider]').waitFor()
      await capture('settings')
      await dialog.locator('[name=embeddingProvider]').selectOption('openai')
      const embedding = dialog.locator('[name=embeddingUrl]')
      assert.equal(await embedding.getAttribute('placeholder'), 'https://api.openai.com/v1')
      await embedding.fill('https://example.org/v1')
      await dialog.getByText('自动补全 /embeddings').waitFor()
      await dialog.locator('[name=embeddingProvider]').selectOption('ollama')
      assert.equal(await embedding.getAttribute('placeholder'), 'http://127.0.0.1:11434')
      assert.equal(await embedding.inputValue(), 'https://example.org/v1')
      await dialog.getByText('服务根地址，自动补全 /api/embed').waitFor()
      await dialog.getByRole('button', { name: '重置' }).click()
      await action('关闭')
      await action('知识库')
      await action('置顶 工程手册')
      await workspace.getByRole('button', { name: '取消置顶 工程手册' }).waitFor()
      await capture('libraries')
      if (process.env.WEKBGO_SCREENSHOTS) {
        // 文档截图只包含插件面板，使用示例名称和描述，避免显示本机路径。
        await action('编辑 WeKnowledge')
        await dialog.getByLabel('知识库名称').fill('项目笔记')
        await dialog.getByLabel('描述').fill('会议纪要、调研记录与每周总结')
        await action('保存')
        await workspace.getByRole('button', { name: '打开 项目笔记' }).waitFor()
        await dialog.waitFor({ state: 'hidden' })
        assert.ok(!(await workspace.innerText()).includes(dir))
        await workspace.locator('.wk-content').screenshot({ path: join(process.env.WEKBGO_SCREENSHOTS, 'overview.png') })
        await action('编辑 项目笔记')
        await dialog.getByLabel('知识库名称').fill('WeKnowledge')
        await dialog.getByLabel('描述').fill('')
        await action('保存')
        await dialog.waitFor({ state: 'hidden' })
      }
      await click('新会话')
      await chatButton.click()
      const chooser = page.getByRole('dialog', { name: '选择知识库' })
      await chooser.getByRole('checkbox').first().waitFor()
      assert.equal(await chooser.getByRole('checkbox').count(), 2)
      const search = chooser.getByRole('searchbox')
      await search.fill('没有这个库')
      await chooser.getByText('未找到匹配的知识库').waitFor()
      await search.fill('')
      await chooser.getByRole('checkbox').first().check()
      await chooser.getByText('确定', { exact: true }).click()
      await page.locator('.wk-chat .wk-trigger[aria-pressed=true]').waitFor()
      await chatButton.click()
      await chooser.getByRole('checkbox').last().check()
      await capture('chat-libraries')
      assert.ok(await chooser.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
      await page.setViewportSize({ width: 375, height: 800 })
      assert.ok(await chooser.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
      await page.setViewportSize({ width: 1280, height: 880 })
      await chooser.getByText('确定', { exact: true }).click()
      await page.locator('.wk-chat .wk-trigger').filter({ hasText: '2' }).first().waitFor()
      await chatButton.click()
      await chooser.getByText('清空', { exact: true }).click()
      await chooser.getByText('确定', { exact: true }).click()
      await page.locator('.wk-chat .wk-trigger[aria-pressed=false]').first().waitFor()
      await openWorkspace()
      await page.emulateMedia({ colorScheme: 'dark' })
      await capture('libraries-dark')
      await page.emulateMedia({ colorScheme: 'light' })
      for (const width of [820, 375, 1280]) {
        await page.setViewportSize({ width, height: 880 })
        await capture('libraries-' + width)
        assert.ok(await workspace.evaluate(el => el.scrollWidth <= el.clientWidth + 1))
      }
      await action('打开 WeKnowledge')
      await workspace.locator('.kb-manager').waitFor()
      await action('知识库')
      await action('移除 工程手册')
      await workspace.getByRole('button', { name: '打开 工程手册' }).waitFor({state:'detached'})
      assert.match(await readFile(join(second, '设备手册.md'), 'utf8'), /离心泵/)
      console.log('侧栏、多库切换、收藏不重启、移除保留原件通过')
    } catch (err) {
      await capture('failure')
      console.error((await page.locator('body').innerText()).slice(0, 650))
      throw err
    }
    await click('插件')
    await click('wekbgo-harness')
    await configure()
    await click('管理知识库')
    await click('目录')
    await page.getByText('暂无结果').first().waitFor()
    // 文件上传到一半收起面板。等待取消回执，再打开面板，确认可以立即开始下一次导入。
    const api = '**/api/wekbgo-harness'
    const resume = Promise.withResolvers()
    const pauseChunk = async route => {
      const { op, args } = route.request().postDataJSON()
      if (op !== 'upload' || args.mode !== 'append') return route.continue()
      await resume.promise
      await route.abort().catch(() => {})
    }
    await page.route(api, pauseChunk)
    try {
      const firstChunk = page.waitForRequest(r => r.url().endsWith('/api/wekbgo-harness') && r.postDataJSON()?.args?.mode === 'append')
      await page.locator('.kb-manager input[type=file]').setInputFiles({
        name: '中断.md', mimeType: 'text/markdown', buffer: Buffer.alloc(256 * 1024, 65),
      })
      await firstChunk
      const cancelled = page.waitForResponse(r => r.url().endsWith('/api/wekbgo-harness') && r.request().postDataJSON()?.args?.mode === 'cancel')
      await click('收起')
      assert.equal((await (await cancelled).json()).data, true)
    } finally {
      resume.resolve()
      await page.unroute(api, pauseChunk)
    }
    await click('管理知识库')
    await click('目录')
    await page.getByText('暂无结果').first().waitFor()
    await page.locator('.kb-manager input[type=file]').setInputFiles({
      name: '样本.md', mimeType: 'text/markdown', buffer: Buffer.from('## 压力容器\n复核超压报警'),
    })
    await page.locator('.kb-job').filter({ hasText: '已完成' }).waitFor()
    await page.getByRole('searchbox', { name: '检索知识库' }).fill('报警')
    await click('检索')
    await page.locator('.kb-row span').first().click()
    await page.locator('.kb-manager pre').filter({ hasText: '超压报警' }).waitFor()
    await click('返回')
    await click('重建索引')
    await page.getByText(/重建索引 · 已完成/).waitFor()
    const root = page.locator('.wekbgo-settings [name=root]')
    const save = page.locator('.wekbgo-settings button[type=submit]')
    const originalRoot = await root.inputValue()
    await click('选择目录')
    assert.equal(await root.inputValue(), originalRoot)
    await page.evaluate(dir => { globalThis.__DSH_DIRECTORY_PICKER__.pick = async () => dir }, join(dir, '选择目录 A'))
    await click('选择目录')
    assert.equal(await root.inputValue(), join(dir, '选择目录 A'))
    await click('重置')
    assert.equal(await root.inputValue(), originalRoot)
    await root.fill(join(dir, 'profiles/smoke/package.json'))
    await save.click()
    await page.getByText('所选路径包含普通文件，请选择文件夹').waitFor()
    if (process.env.WEKBGO_DENIED_DIR) {
      await root.fill(process.env.WEKBGO_DENIED_DIR)
      await save.click()
      await page.getByText('请选择可读写的知识库目录').waitFor()
      assert.equal(await root.inputValue(), process.env.WEKBGO_DENIED_DIR)
      console.log('只读目录拒绝通过')
    }
    const other = await page.context().newPage()
    other.setDefaultTimeout(12000)
    other.on('dialog', dialog => dialog.accept())
    await other.goto(page.url())
    const secondRoot = other.locator('.wekbgo-settings [name=root]')
    await other.getByText('插件', { exact: true }).first().waitFor()
    const intro = other.getByText('开始使用', { exact: true })
    const proceed = other.getByText('继续', { exact: true })
    await intro.or(proceed).first().waitFor({ timeout: 6000 }).catch(() => {})
    if (await proceed.isVisible()) { await proceed.click(); await intro.waitFor() }
    await other.keyboard.press('Escape')
    if (await intro.isVisible()) await other.keyboard.press('Escape')
    await intro.waitFor({ state: 'hidden' })
    if (!(await secondRoot.count())) {
      await other.getByText('插件', { exact: true }).first().click()
      await other.keyboard.press('Escape')
      await other.getByText('wekbgo-harness', { exact: true }).first().click()
      await other.getByRole('button', { name: '配置 wekbgo-harness' }).click()
    }
    await secondRoot.fill(join(dir, '旧窗口'))
    const next = join(dir, '新库 A')
    await root.fill(next)
    await save.click()
    await page.locator('.wekbgo-settings footer [role=status]').filter({hasText: /.+/}).waitFor()
    assert.equal(await page.locator('.wekbgo-settings footer [role=status]').innerText(), '已保存')
    await page.getByText('已保存', { exact: true }).first().waitFor()
    await other.locator('.wekbgo-settings button[type=submit]').click()
    await other.getByText(/设置已更新，未保存|未保存，请重新载入设置/).first().waitFor()
    await other.close()
    await page.locator('.kb-manager').getByText('目录', { exact: true }).click()
    await page.getByText('暂无结果').first().waitFor()
    assert.equal(await page.locator('.kb-row').count(), 0)
    await page.getByRole('button', { name: '返回 wekbgo-harness' }).click()
    await configure()
    assert.equal(await root.inputValue(), next)
    await mkdir(next, { recursive: true })
    await writeFile(join(next, '设备.md'), '设备资料')
    await writeFile(join(next, '记录.md'), '见 [[旧目录/设备]]')
    await writeFile(join(next, '备份.md'), '副本')
    await writeFile(join(next, '原文.md'), '副本')
    await click('管理知识库')
    await click('整理建议')
    await page.locator('label.kb-row').filter({ hasText: '修复链接' }).locator('input').check()
    await click('确认整理')
    await page.locator('label.kb-row').filter({ hasText: '已完成' }).waitFor()
    assert.equal(await readFile(join(next,'记录.md'),'utf8'), '见 [[设备.md]]')
    assert.equal(await readFile(join(next,'备份.md'),'utf8'), '副本')
    await click('整理建议')
    await page.locator('label.kb-row').filter({ hasText: '已完成' }).waitFor()
    const settings = page.locator('.wekbgo-settings')
    if (process.env.WEKBGO_SAMPLE) {
      const chosen = page.waitForEvent('filechooser')
      await click('导入文件')
      await (await chosen).setFiles(process.env.WEKBGO_SAMPLE)
      await page.locator('.kb-job').filter({ hasText: '已完成' }).waitFor({ timeout: 90000 })
      await page.getByRole('searchbox', { name: '检索知识库' }).fill('Albright')
      await click('检索')
      await page.locator('.kb-row span').filter({ hasText: /Albright/i }).first().click()
      await page.locator('.kb-manager pre').filter({ hasText: /Albright/i }).waitFor()
      await click('返回')
      console.log('离线 PDF 导入与回读通过')
    }
    for (const [fixture, issue] of [[process.env.WEKBGO_GRID, '表格边界不清'], [process.env.WEKBGO_GRID_SCAN, '文字跨格']]) {
      if (!fixture) continue
      await page.locator('.kb-manager input[type=file]').setInputFiles(fixture)
      await page.locator('.kb-job').filter({ hasText: fixture.split(/[\\/]/).pop() }).waitFor({ timeout: 60000 })
      await page.locator('.kb-job').getByText('第 1 页', { exact: true }).click({ timeout: 60000 })
      await page.locator('.kb-manager summary').filter({ hasText: issue }).first().click()
      const crop = page.locator('.kb-manager svg[role=img]').first()
      await crop.waitFor()
      assert.ok(await crop.evaluate(el => Math.abs(el.clientWidth/el.clientHeight - el.viewBox.baseVal.width/el.viewBox.baseVal.height) < .02))
      if (process.env.WEKBGO_SCREENSHOTS) await page.screenshot({ path: join(process.env.WEKBGO_SCREENSHOTS, issue + '.png') })
      await click('返回')
      console.log('疑点单元格裁图与原页预览通过')
    }
    await click('收起')
    if (process.env.WEKBGO_PYTHON) {
      await settings.locator('[name=parser]').selectOption('mineru')
      await settings.locator('[name=mineruMode]').selectOption('cloud')
      const parts = settings.getByRole('spinbutton', { name: '最多上传分片数' })
      await parts.fill('7')
      assert.equal(await parts.inputValue(), '7')
      if (process.env.WEKBGO_SCREENSHOTS) await settings.screenshot({ path: join(process.env.WEKBGO_SCREENSHOTS, 'cloud.png') })
      await parts.fill('32')
      await settings.locator('[name=mineruMode]').selectOption('self')
      assert.equal(await parts.count(), 0)
      await settings.locator('[name=mineruMode]').selectOption('compatible')
      await settings.locator('[name=mineruUrl]').fill('https://example.invalid/v1')
      await settings.locator('[name=mineruLayout]').selectOption('local')
      // 随包 BGE 是可加载的 ONNX，但其输入输出不适用于版面分析。
      await settings.locator('[name=layoutModel]').fill(join(import.meta.dirname, '../model/model.onnx'))
      await save.click()
      await settings.getByText('请检查本地布局模型及 ONNX Runtime').waitFor({ timeout: 40000 })
      if (process.env.WEKBGO_TEST_LAYOUT) {
        await settings.locator('[name=layoutModel]').fill(process.env.WEKBGO_TEST_LAYOUT)
        await save.click()
        await settings.getByText('已保存', { exact: true }).first().waitFor({ timeout: 40000 })
        assert.ok((await readFile(join(dir, 'profiles/smoke/cordis.patch.yml'), 'utf8')).includes(basename(process.env.WEKBGO_TEST_LAYOUT)))
        if (process.env.WEKBGO_TEST_LAYOUT_URL) {
          const url = process.env.WEKBGO_TEST_LAYOUT_URL
          assert.equal(new URL(url).hostname, '127.0.0.1')
          const patch = () => readFile(join(dir, 'profiles/smoke/cordis.patch.yml'), 'utf8')
          await settings.locator('[name=mineruLayout]').selectOption('service')
          const input = settings.locator('[name=layoutUrl]')
          await input.fill(url + '/invalid')
          cancelLayout = true
          await Promise.all([page.waitForEvent('dialog'), save.click()])
          await input.fill(url + '/invalid')
          cancelLayout = false
          assert.ok(!(await patch()).includes(url))
          await save.click()
          await settings.getByText(/布局服务检测失败/).waitFor({ timeout: 40000 })
          assert.ok(!(await patch()).includes(url))
          await input.fill(url)
          await save.click()
          await settings.getByText('已保存', { exact: true }).first().waitFor({ timeout: 40000 })
          assert.ok((await patch()).includes(url))
          if (process.env.WEKBGO_SCREENSHOTS) await settings.screenshot({ path: join(process.env.WEKBGO_SCREENSHOTS, 'service.png') })
          console.log('独立布局服务取消、无效响应和保存通过')
        }
        if (process.env.WEKBGO_TEST_MINERU_PDF) {
          await settings.locator('[name=mineruMode]').selectOption('local')
          await save.click()
          await settings.getByText('已保存', { exact: true }).first().waitFor()
          await click('管理知识库')
          const chosen = page.waitForEvent('filechooser')
          await click('导入文件')
          await (await chosen).setFiles(process.env.WEKBGO_TEST_MINERU_PDF)
          const job = page.locator('.kb-job').filter({ hasText: basename(process.env.WEKBGO_TEST_MINERU_PDF) })
          await job.filter({ hasText: /已完成|待复核|失败/ }).waitFor({ timeout: 120000 })
          assert.match(await job.innerText(), /已完成.*2 \/ 2/)
          await page.getByRole('searchbox', { name: '检索知识库' }).fill('494')
          await click('检索')
          await page.locator('.kb-row span').filter({ hasText: '494' }).first().click()
          await page.locator('.kb-manager pre').filter({ hasText: 'Storage tank' }).waitFor()
          if (process.env.WEKBGO_SCREENSHOTS) await page.screenshot({ path: join(process.env.WEKBGO_SCREENSHOTS, 'mineru.png') })
          await click('返回')
          await click('收起')
          console.log('DSH Web 本地 MinerU 多页导入、检索与原页回读通过')
        }
        await settings.locator('[name=parser]').selectOption('auto')
        await save.click()
        await settings.getByText('已保存', { exact: true }).first().waitFor()
      }
      await click('重置')
    }
    await settings.locator('[name=embeddingProvider]').selectOption('openai')
    await settings.locator('[name=embeddingUrl]').fill('https://example.invalid/v1')
    await settings.locator('[name=embeddingModel]').fill('sample')
    const ref = settings.getByRole('button', { name: '停用凭据' })
    const secrets = [crypto.randomUUID(), crypto.randomUUID()]
    for (let i = 0; i < secrets.length; i++) {
      await settings.getByLabel('密钥').fill(secrets[i])
      await click('保存凭据')
      await settings.getByText(i ? '凭据已保存' : '已配置', { exact: true }).waitFor()
      await ref.waitFor()
      assert.equal(await settings.getByLabel('密钥').inputValue(), '')
      if (!i) {
        await save.click()
        await settings.getByText('已保存', { exact: true }).first().waitFor()
        await page.getByRole('button', { name: '返回 wekbgo-harness' }).click()
        await configure()
        await settings.getByText('已配置', { exact: true }).waitFor()
      }
    }
    const patch = await readFile(join(dir, 'profiles/smoke/cordis.patch.yml'), 'utf8')
    assert.match(patch, /WEKBGO_[0-9A-F]{16}_EMBEDDING/)
    for (const value of secrets) assert.ok(!patch.includes(value))
    console.log('DSH Web 凭据创建、重进回显和轮换通过')
    for (const width of [820, 375]) {
      await page.setViewportSize({ width, height: 900 })
      await ref.scrollIntoViewIfNeeded()
      await save.scrollIntoViewIfNeeded()
      if (process.env.WEKBGO_SCREENSHOTS) await page.screenshot({ path: join(process.env.WEKBGO_SCREENSHOTS, width + '.png') })
      assert.ok(await settings.evaluate(node => node.scrollWidth <= node.clientWidth + 1))
    }
    console.log('DSH Web 双窗口设置、导入、检索、重建、换库与选择性整理通过')
  } finally {
    await browser?.close()
    if (server.exitCode === null) {
      const exit = once(server, 'exit')
      server.kill()
      await exit
    }
  }
}
