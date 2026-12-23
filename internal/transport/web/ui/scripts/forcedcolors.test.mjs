// The high-contrast rules in global.css name classes that live in the components: a renamed class would silently
// take the rule with it, so every class they name has to exist.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'

const src = new URL('../src/', import.meta.url)
const css = readFileSync(new URL('styles/global.css', src), 'utf8')
const block = css.slice(css.lastIndexOf('@media (forced-colors: active)'))
const markup = readdirSync(src, { recursive: true }).filter((f) => f.endsWith('.svelte')).map((f) => readFileSync(new URL(f, src), 'utf8')).join('\n')
  .replace(/<style>[\s\S]*?<\/style>/g, '')

test('every class the high-contrast rules name is used by a component', () => {
  const selectors = [...block.replace(/\/\*[\s\S]*?\*\//g, '').matchAll(/([^{}]+)\{[^{}]*\}/g)].map((m) => m[1]).join(' ')
  const names = [...new Set([...selectors.matchAll(/\.([a-zA-Z][\w-]*)/g)].map((m) => m[1]))]
  assert.ok(names.length > 30, 'the block was not found')
  // a class is used as class="... name ...", class:name, or through a class expression such as {variant}
  const used = (n) => new RegExp(`class="[^"]*(?<![\\w-])${n}(?![\\w-])[^"]*"|class:${n}(?![\\w-])|'${n}'`).test(markup)
  assert.deepEqual(names.filter((n) => !used(n)), [])
})

test('what is chosen and the edges of boxes show without backgrounds and shadows', () => {
  for (const s of ['.den.on', '.secs button.on', '.room.on', '.st li.cur', '.table tbody tr.selected td', '.searchbar .q', '.composer textarea', '.den .sample span'])
    assert.ok(block.includes(`${s},`) || block.includes(`${s} {`), s)
  assert.match(block, /\.legend \.lg\.up \{\s*background: CanvasText/)
})
