// A part that folds opens when the page wishes it and stays as the reader leaves it (src/lib/unfold.ts).
import assert from 'node:assert/strict'
import test from 'node:test'
import { loadLib } from './lib-load.mjs'

const { unfold } = await loadLib('unfold.ts')

function details(open = false) {
  const on = {}
  return { open, addEventListener: (type, f) => (on[type] = f), removeEventListener: (type) => delete on[type], click(inside) { inside?.(this); on.click?.() } }
}

test('it opens for the page and folds again when the page is done', () => {
  const el = details(), part = unfold(el, false)
  part.update(true)
  assert.equal(el.open, true)
  part.update(false)
  assert.equal(el.open, false)
})

test('what the reader opened stays open, whatever the page works out meanwhile', () => {
  const el = details(), part = unfold(el, false)
  el.click((it) => (it.open = true)) // the summary
  for (const wish of [false, false, true, false]) part.update(wish)
  assert.equal(el.open, true)
})

test('what the reader folded stays folded until the page has a new reason', () => {
  const el = details(), part = unfold(el, true)
  el.click((it) => (it.open = false))
  part.update(true)
  assert.equal(el.open, false)
  part.update(false)
  part.update(true)
  assert.equal(el.open, true)
})

test('it does not fold under somebody who uses what is inside', () => {
  const el = details(), part = unfold(el, true)
  el.click() // a room in the list
  part.update(false)
  assert.equal(el.open, true)
})
