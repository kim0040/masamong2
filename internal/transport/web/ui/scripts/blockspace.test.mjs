import assert from 'node:assert/strict'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { components, lostSpaces } from './blockspace.mjs'

test('a space at the edge of a block is seen only where words stand beside it', () => {
  const lines = (s) => lostSpaces(s).map(([, line]) => line)
  assert.deepEqual(lines("{n}{#if more} · {more}{/if}"), [1])
  assert.deepEqual(lines("a\n{n}{#if a}x{:else if b} · y{/if}"), [2])
  assert.deepEqual(lines("{#if good}{good} {/if}{bad}"), [1])
  assert.deepEqual(lines("{n}{#if f({ a: 1 })} · {more}{/if}"), [1])
  assert.deepEqual(lines("{n} {#if more} · {more}{/if}"), []) // the space before the block is there
  assert.deepEqual(lines("{n}{#if more}{' '}· {more}{/if}"), [])
  assert.deepEqual(lines("<b>{#if good}{good} {/if}</b>"), []) // nothing after it
  assert.deepEqual(lines("{#if a}\n  <b>x</b>\n{/if}\n<i>y</i>"), [])
})

test('no component loses a space at the edge of a block', () => {
  const found = components(fileURLToPath(new URL('../src', import.meta.url))).flatMap((c) => lostSpaces(c.source).map(([, line]) => `${c.name}:${line}`))
  assert.deepEqual(found, [], "write {' '} there")
})
