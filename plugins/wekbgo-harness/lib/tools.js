const string = { type: 'string' }
const required = { ...string, required: true }
const list = { type: 'array', items: string }
const integer = { type: 'integer' }
const move = { type: 'object', properties: { from: required, to: required, revision: required }, additionalProperties: false }
const scope = { folder: string, tag: string, limit: integer }
export const specs = {
  kb_search: ['检索知识库，回答时引用原始文件及页码。有相关插图时，在对应段落后原样输出 imageMarkdown 中对应的完整代码块。generated 标记 AI 描述，manual 标记人工校正的图片描述。extensions 可提供至多三个相关问法。keyword 只查本地已有索引。宿主禁止审批且混合检索需外发时自动改用 keyword，说明返回的 mode 和 warning。审批失败时停止，不换词重试或遍历本机目录', { query: required, mode: { type: 'string', enum: ['hybrid', 'keyword'] }, extensions: list, ...scope }],
  kb_read: ['读取笔记、章节或原件页。version 指历史版本，revision 校验当前版本。', { path: required, page: integer, figure: string, details: { type: 'boolean' }, heading: string, version: string, revision: string, cursor: string }],
  kb_save: ['新建 Markdown，默认收件箱。FAQ 请同时填写 question 和 answer。', { path: string, content: string, title: string, tags: list, question: string, answer: string, alternatives: list }],
  kb_update: ['更新笔记需最近读取的 expectedHash。移动先用 confirm=false 预览。', { mode: { type: 'string', enum: ['append', 'replace', 'restore', 'move'], required: true }, path: string, content: string, expectedHash: string, version: string, moves: { type: 'array', items: move }, confirm: { type: 'boolean' } }],
  kb_list: ['浏览知识库目录和标签。', { ...scope, cursor: string, mode: { type: 'string', enum: ['recent'] } }],
  kb_inspect: ['检查重复、孤立、失效链接及索引状态。传入 jobId 查询笔记更新、导入或重建任务。向量检测用 embedding。MinerU 检测请在插件设置中操作。', { jobId: string, probe: { type: 'string', enum: ['embedding'] } }],
  kb_import: ['解析并索引已放入知识库的相对路径文件。supplement 仅补充图片理解。', { path: required, figure:string, supplement: {type:'boolean'}, revision: string }],
  kb_reindex: ['从知识库原文重新生成全文和向量索引。回退时先选回上一个模型并设置 mode 为 rollback。', { mode: { type: 'string', enum: ['rebuild','rollback'] } }],
}

function pathCheck(p) {
  if (!p || /[:\\\0]|(^|\/)\.|(^|\/)node_modules(\/|$)|^\/|\/\//iu.test(p)) throw new Error('请使用知识库内的相对路径')
}

export function check(name, args, management = false) {
  const fields = specs[name][1]
  for (const [key, field] of Object.entries(fields)) {
    if (field.required && !Object.hasOwn(args, key)) throw new Error('缺少必要参数')
  }
  for (const [key, value] of Object.entries(args)) {
    if (!Object.hasOwn(fields, key)) throw new Error('未知参数')
    const field = fields[key]
    if (management && name === 'kb_inspect' && key === 'probe' && ['basic','full','table','formula','image'].includes(value)) continue
    if (field.enum && !field.enum.includes(value)) throw new Error('选项无效')
    if (field.type === 'string' && typeof value !== 'string' || field.type === 'boolean' && typeof value !== 'boolean' || field.type === 'array' && !Array.isArray(value)) throw new Error('参数类型无效')
    if (typeof value === 'string' && (!value.trim() || value.includes('\0'))) throw new Error('参数不能为空')
    if (key === 'page' || key === 'limit') {
      if (!Number.isSafeInteger(value) || value < 1 || key === 'limit' && value > 100) throw new Error('页码或数量超出范围')
    }
    if (key === 'path' || key === 'folder') pathCheck(value)
  }
  if (args.jobId && (args.probe || !/^[0-9a-f-]{36}$/.test(args.jobId))) throw new Error('任务编号无效')
  if (args.extensions && (!Array.isArray(args.extensions) || args.extensions.length > 3 || args.extensions.some(v => typeof v !== 'string' || !v.trim() || v.length > 2048))) throw new Error('请提供至多三个相关问法')
  if (name === 'kb_save' && !args.content && !(args.question && args.answer)) throw new Error('请填写正文或问答')
  if (name !== 'kb_update') return
  if (args.mode === 'move') {
    if (!args.moves?.length || args.moves.length > 100) throw new Error('请选择 1 至 100 篇笔记')
    for (const item of args.moves) { pathCheck(item.from); pathCheck(item.to) }
  } else if (!args.path || !args.expectedHash || !(args.mode === 'restore' ? args.version : args.content)) {
    throw new Error('请先读取原文并提供版本和修改内容')
  }
}

export async function previewChange(run, args) {
  async function read(version, firstOnly = false) {
    const parts = []
    let cursor
    do {
      const page = await run('kb_read', { path: args.path, version, revision: version || args.expectedHash, cursor })
      parts.push(page.content)
      if (page.cursor && Number(page.cursor) <= Number(cursor ?? 0)) throw new Error('笔记分页无效')
      cursor = page.cursor
    } while (cursor && !firstOnly)
    return parts.join('')
  }
  const current = await read(undefined, args.mode === 'append')
  if (args.mode === 'append') return '追加内容\n+ ' + args.content.replaceAll('\n', '\n+ ')
  const next = args.mode === 'restore' ? await read(args.version) : args.content
  if (current === next) return '内容相同'
  let start = 0, line = 1, end = 0, common = 0
  while (common < current.length && current[common] === next[common]) {
    if (current[common++] === '\n') { start = common; line++ }
  }
  // 只省略首尾完整的相同行，保留最后一行与末尾换行的差异。
  for (let i = 1; i <= Math.min(current.length, next.length) - start; i++) {
    if (current.at(-i) !== next.at(-i)) break
    if (current.at(-i) === '\n') end = i - 1
  }
  const change = (text, mark) => mark + text.slice(start, text.length - end).replaceAll('\n', '\n' + mark)
  return '第 ' + line + ' 行起\n' + change(current, '− ') + '\n' + change(next, '+ ')
}

export async function permit(ctx, exec, name, args, targets, channels = []) {
  const writing = ['kb_import', 'kb_save', 'kb_update', 'kb_reindex'].includes(name)
  if (!writing && !targets.length && !channels.length) return
  if (args.mode === 'move' && !args.confirm) return
  const action = { kb_save: '新建笔记', kb_import: '导入资料', kb_reindex: args.mode === 'rollback' ? '回退索引' : '重建索引', kb_update: { restore: '恢复笔记', replace: '替换正文', append: '追加正文', move: '移动笔记' }[args.mode], kb_search: '检索知识库', kb_inspect: '检测模型' }
  const reason = [action[name], args.path, args.moves?.map(m => m.from + ' → ' + m.to).join('\n'), ...targets].filter(Boolean).join('\n')
  for (const channel of channels.length ? channels : ['']) {
    exec.signal.throwIfAborted()
    const approval = ctx.approval
    const session = exec.agent?.session
    const policy = (session && approval?.overrideOf?.(session)) ?? approval?.config?.policy
    if (policy === 'never') {
      if (name === 'kb_search' && channels.length) return 'keyword'
      throw new Error('DSH 当前会话禁止审批（never），操作未获批准。请切换到允许询问的权限模式后再操作')
    }
    let result
    try {
      result = await approval?.request?.({ agent: exec.agent, toolName: name, callId: exec.callId, arguments: structuredClone(args),
        reason: channel ? reason + '\n' + channel : reason, signal: exec.signal })
    } catch {
      exec.signal.throwIfAborted()
      throw new Error('DSH 审批请求失败，操作未获批准，请检查审批服务')
    }
    exec.signal.throwIfAborted()
    if (result === 'cancelled') throw new Error('审批已取消，操作未获批准，请停止本次操作')
    if (result === 'rejected') throw new Error('审批被拒绝，操作未获批准。请停止，不要重试或自行遍历本机目录')
    if (result !== 'allowed-once') throw new Error('DSH 审批服务不可用，操作未获批准，请检查审批服务')
  }
}
