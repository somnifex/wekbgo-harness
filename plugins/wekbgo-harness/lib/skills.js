import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'

const descriptions = {
  'wekbgo-document-parser': '导入 PDF、Office、扫描件并复核表格、公式及来源。',
  'wekbgo-organize': '将选定对话保存为笔记，梳理重复、断链、归档和主题。',
}

export function registerSkills(ctx) {
  const candidates = Object.entries(descriptions).map(([name, description]) => {
    const path = fileURLToPath(new URL('../skills/' + name, import.meta.url)).replaceAll('\\', '/')
    return { name, description, invocation: { modelInvocable: true, userInvocable: true },
      provider: 'wekbgo-harness', source: 'bundled', rank: 600,
      resourceBase: { kind: 'directory', path }, locator: path + '/SKILL.md' }
  })
  ctx.skills.registerProvider(() => ({
    name: 'wekbgo-harness',
    async list() { return { candidates, complete: true } },
    async get(candidate, options) {
      const source = candidates.find(x => x.name === candidate.name)
      if (!source) return
      const { rank, locator, ...summary } = source
      const raw = await readFile(locator, { encoding: 'utf8', signal: options?.signal })
      return { ...summary, content: raw.replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n/, '') }
    },
  }))
}
