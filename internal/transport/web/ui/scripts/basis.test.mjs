// The line that says what an answer rested on when nothing was looked up for it.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import ts from 'typescript'

const source = readFileSync(new URL('../src/lib/basis.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext } }).outputText
const { basisOf } = await import(`data:text/javascript,${encodeURIComponent(js)}`)
const answered = (body) => basisOf({ outcome: 'answered', body: { answer: 'It is 330 m tall.', ...body } })

test('an answer for which nothing was looked up says so, and why', () => {
  const b = answered({ memory_state: 'skip', tool_loop: { stop: 'answered' } })
  assert.deepEqual(b, { bare: true, memory: 'not_searched', tools: 'answered', room: null })
  assert.equal(answered({ memory_state: 'search', rag_state: 'insufficient_authorized_candidates' }).memory, 'none_found')
  assert.equal(answered({ memory_state: 'search', rag_state: 'memory_unavailable' }).memory, 'unavailable')
  assert.equal(answered({ memory_state: 'optional_unplanned', rag_state: 'not_attempted' }).memory, 'not_searched')
  assert.equal(answered({ memory_state: 'blocked_disabled', rag_state: 'memory_search_disabled' }).memory, 'off')
  assert.equal(answered({ tool_loop: { stop: 'max_rounds' } }).tools, 'none', 'a reason this page has no words for')
})

test('memory, a tool or a picture that was read is something', () => {
  assert.equal(answered({ hits: [{ rank: 1 }] }).bare, false)
  assert.equal(answered({ tools: [{ tool: 'web.search', ok: true }] }).bare, false)
  assert.equal(answered({ vision: { mode: 'native', images: 1 } }).bare, false)
  assert.equal(answered({ vision: { mode: 'skipped' } }).bare, true, 'a picture nobody looked at')
  assert.equal(answered({ memory_state: 'search', rag_state: 'room_memory' }).bare, false, "found, and in the room's own memory already")
})

test("the room's own memory is told apart from the search", () => {
  const b = answered({ memory_state: 'skip', room_memory: { episodes: ['e1', 'e2'], topics: 1, cards: 1, dropped_hits: 2 } })
  assert.deepEqual(b.room, { episodes: 2, topics: 1, people: 1 })
  assert.equal(answered({ room_memory: { dropped_hits: 1 } }).room, null)
})

test('no answer, or no words kept: nothing to say', () => {
  assert.equal(basisOf({ outcome: 'silent', body: {} }), null)
  assert.equal(basisOf({ outcome: 'answered', body: { body_free: 'off' } }), null)
  assert.equal(basisOf({ outcome: 'error', body: { error: 'x' } }), null)
})
