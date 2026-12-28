import { mermaidConfig } from './mermaidConfig'
import type { Tokens } from 'marked'
import { highlightCode, fenceLanguage } from './codeHighlight.ts'
import 'highlight.js/styles/github.css'
import {
  buildCodeBlockHtml,
  buildMermaidBlockHtml,
  attachMarkdownEnhancementListeners,
  highlightCodeBlocksInContainer,
  syncMermaidExpandButtons,
} from '@/utils/markdownEnhancements'

let loading: Promise<typeof import('mermaid')> | undefined
let initialized: { dark: boolean; promise: Promise<typeof import('mermaid')['default']> } | undefined

function loadMermaid() {
  if (loading) return loading
  const request = import('mermaid')
  loading = request
  request.catch(() => { if (loading === request) loading = undefined })
  return request
}

function ensureMermaidInitialized() {
  const dark = document.documentElement.getAttribute('theme-mode') === 'dark'
  if (initialized?.dark === dark) return initialized.promise
  // Mermaid initialization mutates global settings. Serialize theme changes,
  // including a switch back while an earlier initialization is still pending.
  const previous = initialized?.promise
  const promise = (async () => {
    await previous?.catch(() => undefined)
    const { default: mermaid } = await loadMermaid()
    await mermaid.initialize(mermaidConfig(dark) as Parameters<typeof mermaid.initialize>[0])
    return mermaid
  })()
  initialized = { dark, promise }
  promise.catch(() => { if (initialized?.promise === promise) initialized = undefined })
  return promise
}

let mermaidCount = 0

export const createMermaidCodeRenderer = (idPrefix: string) => {
  return ({ text, lang }: Tokens.Code) => {
    const { html: highlighted, language: highlightLang } = highlightCode(text, lang)
    if (fenceLanguage(lang) === 'mermaid') {
      const id = `${idPrefix}-${++mermaidCount}`
      const inner = `<code class="hljs language-${highlightLang}">${highlighted}</code>`
      return buildMermaidBlockHtml(inner, `id="${id}" data-mermaid="false"`)
    }
    return buildCodeBlockHtml(fenceLanguage(lang) || highlightLang, highlighted, highlightLang)
  }
}

export const renderMermaidToSvg = async (code: string, id?: string): Promise<string | null> => {
  if (!code.trim()) return null
  try {
    const mermaid = await ensureMermaidInitialized()
    await mermaid.parse(code)
    // Mermaid reuses the render id as the SVG root id. Always mint a fresh
    // one so a later render cannot collide with an SVG already in the DOM.
    const renderId = `${id || 'mermaid'}-${++mermaidCount}`
    const { svg } = await mermaid.render(renderId, code)
    return svg
  } catch (e) {
    console.error('Mermaid rendering error:', e)
    return null
  }
}

function mermaidSourceFromElement(el: HTMLElement): string {
  const codeEl = el.querySelector('code')
  return (codeEl?.textContent ?? el.textContent ?? '').trim()
}

export async function appendMermaidSvgCache(
  codes: string[],
  cache: readonly string[],
  idPrefix: string,
): Promise<string[]> {
  const next = cache.slice()
  while (next.length < codes.length) {
    const i = next.length
    const svg = await renderMermaidToSvg(codes[i], `${idPrefix}-${i}`)
    next.push(svg || '')
  }
  return next
}

// SVG 替换源码后，切换主题仍需使用原始内容。节点卸载后允许回收。
const diagrams = new WeakMap<HTMLElement, { source: string }>()

export const renderMermaidInContainer = async (
  rootElement: ParentNode | null | undefined,
  refresh = false,
) => {
  if (!rootElement) return

  const elements = rootElement.querySelectorAll<HTMLElement>(
    refresh ? '.mermaid[data-mermaid]' : '[data-mermaid="false"]',
  )
  for (const el of elements) {
    try {
      const previous = diagrams.get(el)
      if (!previous && el.querySelector('svg')) continue
      const source = previous?.source ?? mermaidSourceFromElement(el)
      if (!source) continue
      const current = { source }
      diagrams.set(el, current)
      const svg = await renderMermaidToSvg(source)
      if (!svg || diagrams.get(el) !== current || !rootElement.contains(el) || !el.isConnected) continue
      el.classList.add('mermaid')
      el.innerHTML = svg
      el.setAttribute('data-mermaid', 'true')
    } catch (e) {
      console.error('Mermaid rendering error:', e)
      continue
    }
  }
}

export async function enhanceMarkdownContainer(
  rootElement: HTMLElement | null | undefined,
): Promise<void> {
  if (!rootElement) return
  attachMarkdownEnhancementListeners(rootElement)
  highlightCodeBlocksInContainer(rootElement)
  await renderMermaidInContainer(rootElement)
  syncMermaidExpandButtons(rootElement)
}
