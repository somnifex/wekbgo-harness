// 默认安装 npm pack 的输出。--archive 直接验证当前版本的归档包。
import { createHash } from 'node:crypto'
import { spawnSync, spawn } from 'node:child_process'
import { existsSync, cpSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'
import { dirname, join, resolve } from 'node:path'
import { homedir } from 'node:os'
import assert from 'node:assert/strict'

if (process.versions.electron) {
  assert.equal(process.env.DSH_HOME, process.cwd())
  assert.equal(homedir(), process.cwd())
  assert.equal(dirname(process.cwd()), import.meta.dirname)
  await boot(process.argv[2])
  console.log('ok')
  process.exit(0)
}

const host = process.env.DSH_DESKTOP || join(process.env.LOCALAPPDATA, 'Programs', 'DeepSeek Harness')
const cliPath = join(host, 'resources/app.asar/dsh/node_modules/@deepseek-ai/dsh-desktop-host/lib/cli.js')
const pkg = JSON.parse(readFileSync(join(import.meta.dirname, '../package.json')))
const filename = pkg.name + '-' + pkg.version + '.tgz'
const pluginDir = join(import.meta.dirname, '..')
const archive = process.argv.includes('--archive')
const packageDir = archive ? join(pluginDir, '../../dist', pkg.name, pkg.version) : pluginDir
const tarball = join(packageDir, filename)
if (archive) {
  const checks = readFileSync(join(packageDir, 'SHA256SUMS'), 'ascii').split(/\r?\n/)
  const digest = createHash('sha256').update(readFileSync(tarball)).digest('hex')
  assert.ok(checks.includes(digest + '  ' + filename), '候选包与 SHA256SUMS 不一致')
  console.log('已核对归档包', filename, digest)
}
const upgradeFrom = process.env.WEKBGO_UPGRADE_FROM && resolve(process.env.WEKBGO_UPGRADE_FROM)
const smartOnly = process.argv.includes('--smart-only')
const browserOnly = process.argv.includes('--browser-only')
const bulkOnline = process.argv.includes('--bulk-online')
const modes = ['samples','half','full'].filter(mode => process.argv.includes('--bulk-' + mode))
const bulkMode = modes[0] || 'samples'
const bulkVerify = process.argv.includes('--bulk-verify')
const bulkSampleVerify = process.argv.includes('--bulk-sample-verify')
const bulkConcurrency = Number(process.env.WEKBGO_BULK_CONCURRENCY || 8)
assert.ok(Number.isSafeInteger(bulkConcurrency) && bulkConcurrency >= 1 && bulkConcurrency <= 8, 'WEKBGO_BULK_CONCURRENCY 须为 1 至 8')
const withWeb = process.argv.includes('--web') || smartOnly || browserOnly
assert.ok(!(smartOnly && browserOnly), '请分开运行 --smart-only 和 --browser-only')
if (smartOnly || browserOnly || process.env.WEKBGO_TEST_AI_KEY) {
  assert.ok(process.env.WEKBGO_SMART_FIXTURES, '请设置 WEKBGO_SMART_FIXTURES')
}
if (process.env.WEKBGO_TEST_AI_KEY) {
  assert.ok(withWeb && !browserOnly, '在线识别测试需要 --web 或 --smart-only')
  assert.ok(process.env.WEKBGO_TEST_AI_URL && process.env.WEKBGO_TEST_RANK_URL, '请设置在线模型和重排服务地址')
}
if (process.env.WEKBGO_PDF_CORPUS) {
  assert.ok(smartOnly && (!process.env.WEKBGO_TEST_AI_KEY || bulkOnline), '在线批量资料需要 --bulk-online')
}
if (bulkOnline) assert.ok(smartOnly && process.env.WEKBGO_PDF_CORPUS && process.env.WEKBGO_TEST_AI_KEY && process.env.WEKBGO_BULK_REPORT, '在线批量测试缺少资料、模型凭据或报告路径')
assert.ok(!modes.length || (modes.length === 1 && bulkOnline), '请选择单一 --bulk-online 测试范围')
assert.ok(!(bulkVerify && bulkSampleVerify),'请分开运行两种快照验证')
const saveSnapshot = bulkOnline || (bulkVerify && !!process.env.WEKBGO_RETRY_REPORT)
if (saveSnapshot) {
  const output = resolve(process.env.WEKBGO_BULK_REPORT)
  assert.ok(!existsSync(output) && !existsSync(join(dirname(output),'vault-snapshot')), '请使用新的批次目录')
}
if (bulkVerify) assert.ok(smartOnly && !bulkOnline && process.env.WEKBGO_BULK_SNAPSHOT && process.env.WEKBGO_TEST_AI_KEY && process.env.WEKBGO_BULK_REPORT, '批量验证缺少快照、模型凭据或报告路径')
if (bulkSampleVerify) assert.ok(smartOnly && !bulkOnline && process.env.WEKBGO_BULK_SNAPSHOT && process.env.WEKBGO_BULK_SOURCE_REPORT && process.env.WEKBGO_TEST_AI_KEY && process.env.WEKBGO_BULK_REPORT, '样本验证缺少快照、样本报告、模型凭据或报告路径')
const dir = mkdtempSync(join(import.meta.dirname, 'profile-'))
const env = {
  ...Object.fromEntries(Object.entries(process.env).filter(([k]) => /^(path|pathext|systemroot|windir|comspec|programfiles|processor_architecture)$/i.test(k))),
  ELECTRON_RUN_AS_NODE: '1', DSH_HOME: dir, DSH_TELEMETRY_DISABLED: '1', HOME: dir, USERPROFILE: dir,
  APPDATA: dir, LOCALAPPDATA: dir, PNPM_MAX_WORKERS:'1', OPENBLAS_NUM_THREADS:'1', PNPM_HOME: dir, TEMP: dir, TMP: dir, TMPDIR: dir,
  XDG_DATA_HOME: dir, XDG_CACHE_HOME: dir, XDG_CONFIG_HOME: dir, npm_config_cache: join(dir, 'npm-cache'),
  npm_config_store_dir: join(dir, 'store'), npm_config_offline: 'true', npm_config_update_notifier: 'false',
}
function electron(...args) {
  const recognition = args[1] === 'recognition'
  const timeout = recognition && bulkOnline ? 12 * 60 * 60 * 1000 : recognition && (bulkVerify || bulkSampleVerify) ? 35 * 60 * 1000 : recognition && env.WEKBGO_PDF_CORPUS ? 2400000
    : recognition || ['vision', 'pdf'].includes(args[1]) ? 420000 : 30000
  const run = spawnSync(join(host, 'DeepSeek Harness.exe'), ['--expose-internals', ...args], {
    cwd: dir, env, windowsHide: true, encoding: 'utf8', timeout, maxBuffer: 8 << 20,
  })
  if (run.error) throw run.error
  assert.equal(run.status, 0, ((run.stderr || '').slice(-3300) + (run.stdout || '').slice(args[1] === 'vision' ? -6500 : -1500)).replace(/^dsh web:.*$/gm,''))
  return (run.stdout || '').replace(/^dsh web:.*$/gm,'')
}
const cli = (...args) => electron(cliPath, ...args)
async function boot(mode) {
  const anchor = pathToFileURL(join(dirname(process.execPath), 'resources/app.asar/dsh/node_modules/@deepseek-ai')).href
  const { runProfile } = await import(anchor + '/dsh/lib/profile-boot.js')
  const { loadLayeredEnv } = await import(anchor + '/dsh-app-boot/lib/index.js')
  const args = ['chat','recognition','browser'].includes(mode) ? ['--no-open', '--host', '127.0.0.1', '--port', '0'] : []
  const { ctx } = await runProfile({ profile: 'smoke', args, patchFiles: [], environment: loadLayeredEnv('dsh') })
  try {
    const tools = ctx.get('tools')
    const names = ['kb_search', 'kb_list', 'kb_save', 'kb_update', 'kb_read', 'kb_inspect', 'kb_import', 'kb_reindex']
    for (const name of names) assert.equal(tools.getRegistration(name)?.name, mode === 'disabled' ? undefined : name)
    const skills = ctx.get('skills')
    for (const name of ['wekbgo-document-parser', 'wekbgo-organize']) {
      const skill = await skills.get(name)
      if (mode === 'disabled') assert.equal(skill, undefined)
      else assert.ok(skill?.content.length > 100, name)
    }
    if (mode === 'disabled') return
    if (mode === 'browser') {
      const { installVisionAdapter } = await import('./recognition-smoke.mjs')
      await installVisionAdapter(ctx, anchor, { emptyOnCall: 4 })
      await new Promise(() => {}) // Web 回归结束时由父进程关闭隔离宿主。
    }
    if (mode === 'recognition') {
      if (process.env.WEKBGO_BULK_VERIFY) {
        const { testBulkVerification } = await import('./bulk-online.mjs')
        return await testBulkVerification(ctx, anchor)
      }
      if (process.env.WEKBGO_BULK_ONLINE) {
        const { testBulkOnline } = await import('./bulk-online.mjs')
        return await testBulkOnline(ctx, anchor)
      }
      const { testRecognition } = await import('./recognition-smoke.mjs')
      return await testRecognition(ctx, anchor, process.argv[3])
    }
    if (mode === 'chat') {
      const handler = ctx.get('connection').createSharedFetchHandler('/api')
      const sessionId = 'session-' + crypto.randomUUID()
      const request = (ids, kind = 'owner') => handler.fetch(new Request('http://localhost/api/wekbgo-harness', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ op: 'selection', args: { sessionId, ids } }),
      }), { principal: { kind } })
      const select = async ids => (await request(ids)).json()
      assert.equal((await request([], 'guest')).status, 403)
      const before = await select()
      assert.deepEqual(before.ids, [])
      const ids = [before.libraries[0].id]
      assert.match((await select(ids)).error, /有效会话/)
      // 使用宿主的真实首轮调度；只有模型输出由本地适配器提供。
      const { LlmAdapter, createUserMessage } = await import(anchor + '/dsh-llm/lib/index.js')
      const provider = 'wekbgo-test', model = 'offline-chat'
      const turns = []
      class ChatAdapter extends LlmAdapter {
        async resolveModel() { return { provider, id: model, name: model, inputModalities: ['text'] } }
        async listModels() { return [await this.resolveModel()] }
        async *stream(options) {
          const first = turns.length === 0
          turns.push(options.messages)
          const block = first ? { type: 'tool-call', id: 'test-list', name: 'kb_list', arguments: '{}' } : { type: 'text', text: '完成' }
          yield { type: 'block-start', index: 0, blockType: block.type }
          if (first) yield { type: 'tool-call-delta', index: 0, id: block.id, name: block.name, argumentsDelta: block.arguments }
          else yield { type: 'text-delta', index: 0, text: block.text }
          yield { type: 'block-end', index: 0, block }
          yield { type: 'usage', usage: { inputTokens: 35, outputTokens: 24 } }
          yield { type: 'finish', reason: { kind: first ? 'tool-calls' : 'stop' } }
        }
      }
      const unregister = ctx.get('llm').registerAdapter([provider], new ChatAdapter())
      const create = async id => {
        const { agent } = await ctx.get('agents').create({ sessionId: id, meta: { cwd: process.cwd() },
          agentOptions: { provider, model } })
        await agent.whenIdle()
        return agent
      }
      const agent = await create(sessionId)
      const other = await create('session-' + crypto.randomUUID())
      assert.equal(tools.getRegistration('kb_list', agent), undefined)
      await select(ids)
      await agent.runMaintenance(async () => assert.match((await select([])).error, /当前对话/))
      const tool = tools.getRegistration('kb_list', agent)
      assert.ok(tool)
      assert.equal(tools.getRegistration('kb_list', other), undefined)
      const list = () => tool.execute({}, { agent, signal: AbortSignal.timeout(10000) })
      assert.equal(JSON.parse(await list()).library, ids[0])
      agent.followup(createUserMessage({ content: [{ type: 'text', text: '列出所选库的资料' }], source: { kind: 'user' } }))
      await agent.whenIdle()
      unregister()
      assert.equal(agent.session.id, sessionId)
      assert.ok(turns.length >= 2, '未完成首条消息的工具调用：' + turns.length)
      assert.ok(JSON.stringify(turns[0]).includes(ids[0]), '未传递知识库编号')
      const result = turns.flat().find(message => message.role === 'tool')
      assert.ok(JSON.stringify(result?.content || []).includes(ids[0]), '工具未返回所选库')
      await select([])
      assert.equal(tools.getRegistration('kb_list', agent), undefined)
      await assert.rejects(list(), /未选择/)
      await select(ids)
      assert.ok(tools.getRegistration('kb_list', agent))
      return
    }
    if (mode === 'rollback') {
      // 只在隔离档案的测试进程内让写入后的首次重载失败，交由真实配置编辑器回滚。
      const editor = ctx.get('configEditor'), settings = ctx.get('settings')
      const file = join(process.cwd(), 'profiles/smoke/cordis.patch.yml')
      const before = readFileSync(file, 'utf8')
      const ns = 'wekbgo-harness'
      const revision = settings.describe().find(row => row.ns === ns).revision
      const original = editor.reconcile
      let rejected = false, restored = false
      editor.reconcile = async function (patches, required) {
        if (!rejected && required?.includes(ns)) {
          rejected = readFileSync(file, 'utf8').includes('rollback-target')
          throw new Error('测试重载失败')
        }
        await original.call(this, patches, required)
        if (rejected) restored = true
      }
      try {
        const op = { op: 'set', path: ['root'], value: join(process.cwd(), 'rollback-target') }
        await assert.rejects(settings.mutate(ns, [op], revision))
        assert.ok(rejected && restored, '未触发宿主回滚')
        assert.equal(readFileSync(file, 'utf8'), before)
      } finally { editor.reconcile = original }
      return
    }
    if (mode === 'pdf') {
      const { testPdfRoutes } = await import('./vision-host.mjs')
      return await testPdfRoutes(ctx, anchor, process.argv[3])
    }
    const { agent } = await ctx.get('agents').create({
      sessionId: 'session-' + crypto.randomUUID(), meta: { cwd: process.cwd() },
      agentOptions: { ...ctx.get('agentDefaultModel').currentSelection() },
    })
    await agent.whenIdle()
    if (mode === 'vision') {
      const { testVision } = await import('./vision-host.mjs')
      return await testVision(ctx, agent, anchor, process.argv[3])
    }
    const run = async (name, args) => JSON.parse(await tools.getRegistration(name).execute(args, {
      agent, signal: AbortSignal.timeout(10000), callId: crypto.randomUUID(),
    }))
    const path = '收件箱/设备检查.md'
    const payload = { path, content: '检验压力保护设备' }
    if (mode === 'approval') {
      const query = { query:'压力保护', folder:'收件箱', limit:1 }
      const prompts = []
      ctx.on('approval/request', async req => {
        prompts.push(req.reason)
        return prompts.length === 1 ? 'allowed-once' : 'rejected'
      })
      agent.session.append('turn/start', { turn: 1 })
      try {
        agent.session.append('approval/policy', { policy:'never' })
        for (const mode of [undefined, 'hybrid', 'keyword']) {
          const result = await run('kb_search', mode ? {...query,mode} : query)
          assert.equal(result.mode,'keyword')
          assert.equal(result.results[0].path,path)
          assert.equal(result.warning.includes('never'),mode !== 'keyword')
        }
        await assert.rejects(run('kb_save',payload),/never/)
        await assert.rejects(run('kb_reindex',{}),/never/)
        await assert.rejects(run('kb_import',{path}),/never/)
        assert.equal(prompts.length,0)
        agent.session.append('approval/policy', { policy:'ask' })
        await assert.rejects(run('kb_search',query),/拒绝/)
        assert.equal(prompts.length,2)
        assert.match(prompts[0],/向量化查询/)
        assert.match(prompts[1],/重排检索片段/)
      } finally {
        agent.session.append('turn/end', { turn: 1, reason: { kind: 'completed' } })
      }
      return
    }
    if (mode === 'restart') {
      for (const [method, jobId] of Object.entries(JSON.parse(readFileSync('jobs.json', 'utf8')))) {
        const job = await run('kb_inspect', { jobId })
        assert.equal(job.state, '已完成')
        assert.equal(job.method, method)
        assert.equal(job.report.indexed, 1)
      }
      assert.equal((await run('kb_list', {})).total, 1)
      assert.equal((await run('kb_search', { query: '压力保护' })).results[0].path, path)
      return
    }
    // 用宿主审批服务和真实会话日志，仅模拟用户的拒绝与批准选择。
    let decision = 'rejected'
    const approvals = []
    ctx.on('approval/request', async req => {
      approvals.push(req.toolName)
      return decision
    })
    agent.session.append('turn/start', { turn: 1 })
    try {
      await assert.rejects(run('kb_save', payload), /未获批准/)
      assert.equal((await run('kb_list', {})).total, 0)
      decision = 'allowed-once'
      const saved = await run('kb_save', payload)
      assert.ok(saved.indexed)
      assert.equal((await run('kb_read', { path })).revision, saved.revision)
      const updated = await run('kb_update', { path, mode: 'append', content: '复核完成', expectedHash: saved.revision })
      const imported = await run('kb_import', { path })
      const rebuilt = await run('kb_reindex', {})
      assert.ok(updated.jobId && updated.revision !== saved.revision)
      assert.ok(imported.jobId && rebuilt.jobId && imported.jobId !== rebuilt.jobId)
      writeFileSync('jobs.json', JSON.stringify({ kb_update: updated.jobId, kb_import: imported.jobId, kb_reindex: rebuilt.jobId }))
      assert.deepEqual(approvals, ['kb_save', 'kb_save', 'kb_update', 'kb_import', 'kb_reindex'])
      assert.equal((await run('kb_inspect', {})).notes, 1)
      assert.equal((await run('kb_search', { query: '压力保护' })).results[0].path, path)
    } finally {
      agent.session.append('turn/end', { turn: 1, reason: { kind: 'completed' } })
    }
  } finally {
    await ctx.fiber.dispose()
  }
}
try {
  const initial = cli('--profile', 'smoke', '--from-default-profile', 'headless', '--dump-config')
  assert.doesNotMatch(initial, /^- id: wekbgo-harness\s*$/m)
  const invalid = join(dir, 'invalid.tgz')
  writeFileSync(invalid, 'invalid archive')
  assert.throws(() => cli('plugin', '--profile', 'smoke', 'add', invalid))
  assert.doesNotMatch(cli('--profile', 'smoke', '--dump-config'), /^- id: wekbgo-harness\s*$/m)
  cli('plugin', '--profile', 'smoke', 'add', upgradeFrom || tarball)
  const loaded = cli('--profile', 'smoke', '--dump-config')
  assert.equal(loaded.match(/^- id: wekbgo-harness\s*$/gm)?.length, 1)
  const patch = join(dir, 'profiles/smoke/cordis.patch.yml')
  const base = '- id: headless-runner\n  disabled: true\n- id: headless-startup\n  disabled: true\n'
  writeFileSync(patch, base + '- id: wekbgo-harness\n  config:\n    root: ' + JSON.stringify(join(dir, 'vault')) + '\n')
  function launch(mode) {
    assert.match(electron(import.meta.filename, mode), /^ok$/m)
  }
  if (process.env.WEKBGO_VISION_FIXTURES && !browserOnly && !smartOnly) {
    if (process.env.WEKBGO_PYTHON) env.WEKBGO_PYTHON = process.env.WEKBGO_PYTHON
    const isolated = readFileSync(patch, 'utf8')
    writeFileSync(patch, isolated.replace('- id: headless-startup\n  disabled: true\n', ''))
    console.log(electron(import.meta.filename, 'vision', process.env.WEKBGO_VISION_FIXTURES, process.env.WEKBGO_VISION_LIVE || 'offline'))
    if (env.WEKBGO_PYTHON) {
      if (process.env.WEKBGO_TEST_OCR === '1') env.WEKBGO_TEST_OCR = '1'
      writeFileSync(patch, base + '- id: wekbgo-harness\n  config:\n    root: ' + JSON.stringify(join(dir, 'pdf-vault')) + '\n    parser: vlm\n    parseAll: true\n')
      console.log(electron(import.meta.filename, 'pdf', process.env.WEKBGO_VISION_FIXTURES))
    }
    writeFileSync(patch, isolated)
  }
  if (!smartOnly && !browserOnly) {
    launch('install')
    if (upgradeFrom) {
      // 原件、索引、历史和设置一并备份，旧版验证只使用独立还原的副本。
      const backup = join(dir, 'backup')
      const before = readFileSync(patch, 'utf8')
      cpSync(join(dir, 'vault'), backup, { recursive: true })
      cli('plugin', '--profile', 'smoke', 'add', tarball)
      const installed = join(dir, 'profiles/smoke/node_modules', pkg.name, 'package.json')
      assert.equal(JSON.parse(readFileSync(installed)).version, pkg.version)
      launch('restart')
      console.log('旧进程退出后原地升级，原有配置、笔记、任务和检索通过')
      const upgraded = readFileSync(patch, 'utf8')
      const restored = join(dir, 'restored')
      cpSync(backup, restored, { recursive: true })
      cli('plugin', '--profile', 'smoke', 'add', upgradeFrom)
      writeFileSync(patch, before.replace(JSON.stringify(join(dir,'vault')), JSON.stringify(restored)))
      launch('restart')
      assert.deepEqual(readFileSync(join(restored,'收件箱','设备检查.md')), readFileSync(join(backup,'收件箱','设备检查.md')))
      cli('plugin', '--profile', 'smoke', 'add', tarball)
      writeFileSync(patch, upgraded)
      console.log('旧版独立恢复备份后，原件、任务和检索通过')
    }
    const localConfig = readFileSync(patch, 'utf8')
    const external = { root:join(dir,'vault'), embeddingProvider:'openai', embeddingUrl:'http://127.0.0.1:1/v1',
      embeddingModel:'sample-embed', rerank:true, rerankUrl:'http://127.0.0.1:1/rank', rerankModel:'sample-rank' }
    writeFileSync(patch, base + '- id: wekbgo-harness\n  config: ' + JSON.stringify(external) + '\n')
    try { launch('approval') } finally { writeFileSync(patch, localConfig) }
    console.log('禁止审批时只查本地索引并拒绝写入，恢复询问后逐个渠道审批通过')
    launch('rollback')
    launch('restart')
    writeFileSync(patch, base + '- id: wekbgo-harness\n  disabled: true\n')
    launch('disabled')
    writeFileSync(patch, base)
    cli('plugin', '--profile', 'smoke', 'remove', pkg.name)
    const removed = cli('--profile', 'smoke', '--dump-config')
    assert.doesNotMatch(removed, /^- id: wekbgo-harness\s*$/m)
    assert.ok(!JSON.parse(readFileSync(join(dir, 'profiles/smoke/package.json'))).dependencies?.[pkg.name])
    const note = readFileSync(join(dir, 'vault', '收件箱', '设备检查.md'), 'utf8')
    assert.match(note, /检验压力保护设备/)
    assert.match(note, /复核完成/)
  }
  if (withWeb) {
    const { webSmoke } = await import('./web-smoke.mjs')
    cli('--profile', 'smoke', '--from-default-profile', 'web', '--dump-config')
    if (process.argv.includes('--install-guide')) {
      const startBrowser = () => spawn(join(host, 'DeepSeek Harness.exe'), [cliPath,'--profile','smoke','--no-open','--host','127.0.0.1','--port','0'],{cwd:dir,env,windowsHide:true})
      await webSmoke(startBrowser(),dir,tarball)
      await webSmoke(startBrowser(),dir)
    } else await verifyInstalledWeb(webSmoke)
  }
  async function verifyInstalledWeb(webSmoke) {
    cli('plugin', '--profile', 'smoke', 'add', tarball)
    writeFileSync(patch, '- id: wekbgo-harness\n')
    if (process.env.WEKBGO_PYTHON) env.WEKBGO_PYTHON = process.env.WEKBGO_PYTHON
    if (process.env.WEKBGO_TEST_MINERU_PDF && process.env.MINERU_MODEL_BASE_DIR) env.MINERU_MODEL_BASE_DIR = process.env.MINERU_MODEL_BASE_DIR
    if (process.env.WEKBGO_SMART_FIXTURES && !browserOnly) {
      const root = join(dir,'smart-vault')
      const row = { root, registration:crypto.randomUUID(), smartDefault:true, name:'合成资料' }
      const config = { root, librariesInitialized:true, libraries:[row] }
      if (bulkVerify || bulkSampleVerify) {
        cpSync(resolve(process.env.WEKBGO_BULK_SNAPSHOT),root,{recursive:true})
        env.WEKBGO_BULK_VERIFY='1'
        if (bulkSampleVerify) env.WEKBGO_BULK_SOURCE_REPORT=resolve(process.env.WEKBGO_BULK_SOURCE_REPORT)
        else if (process.env.WEKBGO_RETRY_REPORT) env.WEKBGO_RETRY_REPORT=resolve(process.env.WEKBGO_RETRY_REPORT)
      }
      if(process.env.WEKBGO_RECALL) env.WEKBGO_RECALL=resolve(process.env.WEKBGO_RECALL)
      if (process.argv.includes('--figures')) { config.imageUnderstanding=true; env.WEKBGO_FIGURE_TEST='1' }
      if (process.env.WEKBGO_PDF_CORPUS) {
        env.WEKBGO_PDF_CORPUS = resolve(process.env.WEKBGO_PDF_CORPUS)
        Object.assign(config, { visionSelection:'current', offlineOcr:'off' })
      }
      if (bulkOnline) {
        env.WEKBGO_BULK_ONLINE = '1'
        env.WEKBGO_BULK_MODE = bulkMode
        env.WEKBGO_BULK_CONCURRENCY = String(bulkConcurrency)
        if(process.env.WEKBGO_BULK_SAMPLE_PATTERNS) env.WEKBGO_BULK_SAMPLE_PATTERNS=process.env.WEKBGO_BULK_SAMPLE_PATTERNS
      }
      if (bulkOnline || bulkVerify || bulkSampleVerify) {
        env.WEKBGO_BULK_REPORT = resolve(process.env.WEKBGO_BULK_REPORT)
        Object.assign(config, { parser:'smart', offlineOcr:'off', recognitionScope:'scan', imageUnderstanding:true,
          visionConcurrency:bulkConcurrency, visionMaxTokens:8192, visionRetries:2, visionTimeout:180 })
      }
      if (process.env.WEKBGO_TEST_AI_KEY) {
        env.WEKBGO_TEST_AI_KEY = process.env.WEKBGO_TEST_AI_KEY
        env.WEKBGO_TEST_AI_URL = process.env.WEKBGO_TEST_AI_URL
        if(process.env.WEKBGO_ONLINE_BUSINESS) env.WEKBGO_ONLINE_BUSINESS='1'
        if (process.env.WEKBGO_PUBLIC_PDF) env.WEKBGO_PUBLIC_PDF = resolve(process.env.WEKBGO_PUBLIC_PDF)
        Object.assign(config,{ ...(process.env.WEKBGO_ONLINE_BUSINESS && {visionConnection:'compatible',visionUrl:env.WEKBGO_TEST_AI_URL,visionModel:'Qwen4-35B-A3B',visionCredential:'WEKBGO_TEST_VISION'}), embeddingProvider:'openai',embeddingModel:'Qwen3-Embedding-8B',embeddingUrl:env.WEKBGO_TEST_AI_URL,
          rerank:true,rerankUrl:process.env.WEKBGO_TEST_RANK_URL,rerankModel:'Qwen3-Reranker-8B',
          embeddingCredential:'WEKBGO_TEST_EMBED',rerankCredential:'WEKBGO_TEST_RANK' })
        if (bulkOnline || bulkVerify || bulkSampleVerify) Object.assign(config, {visionConnection:'compatible',visionUrl:env.WEKBGO_TEST_AI_URL,visionModel:'Qwen4-35B-A3B',visionCredential:'WEKBGO_TEST_VISION'})
      }
      const oldPython = env.WEKBGO_PYTHON
      delete env.WEKBGO_PYTHON
      writeFileSync(patch,'- id: wekbgo-harness\n  config: ' + JSON.stringify(config) + '\n')
      try { console.log(electron(import.meta.filename, 'recognition', process.env.WEKBGO_SMART_FIXTURES)) }
      finally {
        delete env.WEKBGO_TEST_AI_KEY
        if (oldPython) env.WEKBGO_PYTHON = oldPython
        writeFileSync(patch, '- id: wekbgo-harness\n')
      }
    }
    if (!smartOnly) {
      if (!browserOnly) {
        launch('chat')
        console.log('真实 Web 会话隔离、首条消息离线工具调度、忙时改选拒绝及清空撤权通过')
      }
      if (browserOnly && process.argv.includes('--review-queue')) env.WEKBGO_REVIEW_QUEUE='1'
      if (browserOnly && process.argv.includes('--diagnostic')) env.WEKBGO_DIAGNOSTIC='1'
      const web = spawn(join(host, 'DeepSeek Harness.exe'), [
        '--expose-internals', ...(browserOnly ? [import.meta.filename,'browser'] : [cliPath, '--profile', 'smoke', '--no-open', '--host', '127.0.0.1', '--port', '0']),
      ], { cwd: dir, env, windowsHide: true })
      await webSmoke(web, dir)
      cli('plugin', '--profile', 'smoke', 'remove', pkg.name)
      if (!browserOnly) assert.match(readFileSync(join(dir, 'WeKnowledge/资料/样本.md'), 'utf8'), /超压报警/)
    }
  }
  if (!smartOnly && !browserOnly) console.log('DSH 临时配置安装、八个工具、两份技能、授权、检索、重载失败回滚、重启、禁用和卸载后保留原文均通过')
} finally {
  if (saveSnapshot && existsSync(join(dir,'smart-vault'))) {
    const snapshot = join(dirname(resolve(process.env.WEKBGO_BULK_REPORT)), 'vault-snapshot')
    cpSync(join(dir,'smart-vault'),snapshot,{recursive:true})
    console.log('已保存批量测试知识库快照')
  }
  rmSync(dir, { recursive: true, force: true, maxRetries: 8 })
}
