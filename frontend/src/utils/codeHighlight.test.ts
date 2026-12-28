import assert from 'node:assert/strict'
import test from 'node:test'
import { highlightCode, fenceLanguage } from './codeHighlight.ts'

test('fence metadata never becomes a language or triggers guessing', () => {
  assert.equal(fenceLanguage(' Mermaid {theme=dark}'), 'mermaid')
  assert.match(highlightCode('const foo = 1', 'js {1}').html, /hljs-keyword/)
  assert.equal(highlightCode('<em>const foo = 1</em>', 'unknown').html, '&lt;em&gt;const foo = 1&lt;/em&gt;')
  assert.equal(highlightCode('const x = 1'.repeat(4096)).language, 'plaintext')
  for (const language of ['erlang', 'fsharp', 'haskell']) assert.equal(highlightCode('x', language).language, language)
})
