// No console text is set under 12px: neither a fixed size in a component nor the compact density's scale.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'

const src = new URL('../src/', import.meta.url)
const files = readdirSync(src, { recursive: true }).filter((f) => /\.(svelte|css)$/.test(f))

test('no fixed font size under 12px', () => {
  const small = files.flatMap((f) => [...readFileSync(new URL(f, src), 'utf8').matchAll(/font-size:\s*([\d.]+)px/g)].filter((m) => Number(m[1]) < 12).map((m) => `${f}: ${m[0]}`))
  assert.deepEqual(small, [])
})

test('compact density states its small sizes in pixels of at least 12', () => {
  const css = readFileSync(new URL('styles/global.css', src), 'utf8')
  const from = css.indexOf(":root[data-density='compact'] {")
  const block = css.slice(from, css.indexOf('}', from))
  for (const name of ['--text-xs', '--text-sm', '--text-base']) {
    const m = new RegExp(`${name}: ([\\d.]+)px;`).exec(block)
    assert.ok(m && Number(m[1]) >= 12, `${name} in compact density`)
  }
})

test('the memory search box shrinks to a phone at large density', () => {
  const memory = readFileSync(new URL('../src/pages/Memory.svelte', import.meta.url), 'utf8')
  assert.match(memory, /\n  \.q \{[^}]*min-width: 0;/)
})
