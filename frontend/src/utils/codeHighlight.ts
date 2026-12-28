import hljs from 'highlight.js/lib/common'
import cmake from 'highlight.js/lib/languages/cmake'
import clojure from 'highlight.js/lib/languages/clojure'
import dart from 'highlight.js/lib/languages/dart'
import dockerfile from 'highlight.js/lib/languages/dockerfile'
import dos from 'highlight.js/lib/languages/dos'
import elixir from 'highlight.js/lib/languages/elixir'
import erlang from 'highlight.js/lib/languages/erlang'
import fsharp from 'highlight.js/lib/languages/fsharp'
import haskell from 'highlight.js/lib/languages/haskell'
import latex from 'highlight.js/lib/languages/latex'
import lisp from 'highlight.js/lib/languages/lisp'
import powershell from 'highlight.js/lib/languages/powershell'
import protobuf from 'highlight.js/lib/languages/protobuf'
import vim from 'highlight.js/lib/languages/vim'
import scala from 'highlight.js/lib/languages/scala'
import groovy from 'highlight.js/lib/languages/groovy'

const extras = {
  cmake, clojure, dart, dockerfile, dos, elixir, erlang, fsharp,
  haskell, latex, lisp, powershell, protobuf, vim, scala, groovy,
}
for (const [name, grammar] of Object.entries(extras)) hljs.registerLanguage(name, grammar)
hljs.registerAliases(['mermaid', 'text', 'txt'], { languageName: 'plaintext' })
hljs.registerAliases(['vue', 'svelte', 'astro'], { languageName: 'xml' })

export function fenceLanguage(info?: string | null) {
  return info?.trim().split(/[\s{]/, 1)[0].toLowerCase() ?? ''
}

export function highlightCode(text: string, info?: string | null) {
  const lang = fenceLanguage(info)
  const plain = () => ({
    language: 'plaintext',
    html: text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;'),
  })
  if (lang ? !hljs.getLanguage(lang) : !!info?.trim() || text.length > 32_768) return plain()
  try {
    const result = lang ? hljs.highlight(text, { language: lang }) : hljs.highlightAuto(text)
    return { html: result.value, language: result.language || 'plaintext' }
  } catch {
    return plain()
  }
}
