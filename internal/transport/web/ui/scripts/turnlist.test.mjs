// The list of conversations while new ones come in: nothing on the screen moves or disappears without a reason.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import ts from 'typescript'

const source = readFileSync(new URL('../src/lib/turnlist.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext } }).outputText
const { mergeNewest, withFresh, turnViews, turnsHref } = await import(`data:text/javascript,${encodeURIComponent(js)}`)

const row = (n, extra = {}) => ({ id: `t${n}`, at: `2026-12-24T00:${String(n).padStart(2, '0')}:00Z`, ...extra })
const rows = (from, to) => Array.from({ length: from - to + 1 }, (_, i) => row(from - i)) // newest first
const ids = (list) => list.map((r) => r.id).join(' ')

test('a new conversation comes on top and the pages loaded before stay', () => {
  const list = rows(20, 1) // two pages of ten
  const m = mergeNewest(list, rows(21, 12), true)
  assert.equal(ids(m.fresh), 't21')
  assert.equal(m.rows.length, 20)
  assert.equal(m.gap, false)
  assert.equal(ids(withFresh(m.rows, m.fresh)), ids(rows(21, 1)))
})

test('a row that changed is replaced where it is', () => {
  const m = mergeNewest(rows(5, 1), [row(5), row(4, { mark: 'wrong' }), row(3), row(2), row(1)], false)
  assert.equal(m.fresh.length, 0)
  assert.equal(m.rows[1].mark, 'wrong')
})

test('a row that is gone goes, one that the reader just marked stays, and older pages are not judged by the newest one', () => {
  const list = rows(20, 1)
  const page = rows(20, 11).filter((r) => r.id !== 't15' && r.id !== 't14')
  page.push(row(10)) // the page is full again: it reaches one row further
  const m = mergeNewest(list, page, true, new Set(['t14']))
  assert.ok(!ids(m.rows).split(' ').includes('t15'), 'deleted')
  assert.ok(ids(m.rows).split(' ').includes('t14'), 'marked just now: it matches no more, and its reader is still there')
  assert.ok(ids(m.rows).split(' ').includes('t1'), 'from an older page')
})

test('when more came than a page holds, the page is the new list', () => {
  const m = mergeNewest(rows(10, 1), rows(60, 51), true)
  assert.equal(m.gap, true)
  assert.equal(m.fresh.length, 10)
  assert.equal(mergeNewest([], rows(10, 1), true).gap, false, 'an empty list has no gap')
  assert.equal(mergeNewest(rows(3, 1), rows(6, 4), false).gap, false, 'everything there is fits the page: the old rows are gone')
})

test('an older conversation that matches now comes to its place, and nothing is there twice', () => {
  assert.equal(ids(withFresh([row(9), row(5), row(1)], [row(7)])), 't9 t7 t5 t1')
  assert.equal(ids(withFresh([row(9), row(5)], [row(9), row(5)])), 't9 t5')
})

test('every view asks the server for something, and a number links to it', () => {
  for (const [name, v] of Object.entries(turnViews)) assert.ok(v.group && Object.keys(v.input).length, name)
  assert.equal(turnsHref('correction', 30), '/turns?view=correction&days=30')
})
