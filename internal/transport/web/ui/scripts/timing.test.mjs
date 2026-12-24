// The time of one reply as bars: where a step ran, not only how long it took.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import ts from 'typescript'

const source = readFileSync(new URL('../src/lib/timing.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext } }).outputText
const { timingOf, timingLabel, timingLine } = await import(`data:text/javascript,${encodeURIComponent(js)}`)

test('the bars begin at the last message: the wait for more of them comes first', () => {
  const time = timingOf({
    spans: [{ name: 'planner', start_ms: 100, end_ms: 2300 }, { name: 'tool_loop', start_ms: 100, end_ms: 3900 }, { name: 'answer', start_ms: 3900, end_ms: 8600 }],
    timing_ms: { hold: 1500, hold_first: 4000, plan: 2200, tool_loop: 3800, answer: 4700, first_send: 8700 }, waited_on: 'loop',
  }, 9000)
  assert.deepEqual(time.bars.map((b) => [b.name, b.start, b.end]), [['hold', 0, 1500], ['planner', 1600, 3800], ['tool_loop', 1600, 5400], ['answer', 5400, 10100]])
  assert.equal(time.first, 10200, 'the first message is counted from the last message too')
  assert.equal(time.total, 10500, 'steps that ran at once are not added together')
  assert.equal(time.longest.name, 'answer')
  assert.deepEqual(time.bars.map((b) => b.waiting), [true, false, false, false])
  assert.equal(time.first - time.hold, 8700, 'the wait before the turn is told apart: the list counts without it')
  assert.equal(time.waitedOn, 'loop')
})

test('the bars in words: the first message, the longest step, what was waited for', () => {
  const say = (k, a = {}) => [k, ...Object.values(a)].join(' ')
  const line = (body) => timingLine(timingOf(body, 9000), say, () => true, (id) => id, (v) => `${v}ms`)
  const spans = [{ name: 'planner', start_ms: 100, end_ms: 2300 }, { name: 'answer', start_ms: 2300, end_ms: 8600 }]
  assert.equal(line({ spans, timing_ms: { hold: 1500, first_send: 8700 }, waited_on: 'planner' }), 'timing.first_held 10200ms 1500ms timing.longest timing.answer 6300ms timing.waited.planner')
  assert.equal(line({ spans, timing_ms: { first_send: 8700 } }), 'timing.first 8700ms timing.longest timing.answer 6300ms')
  assert.equal(line({ spans }), 'timing.longest timing.answer 6300ms', 'a trial reply is not sent to anybody')
})

test('an older record knows how long a step took and not when it ran', () => {
  const time = timingOf({ timing_ms: { plan: 2200, answer: 4700, first_send: 8000, memory: 0 } }, 9000)
  assert.equal(time.placed, false)
  assert.deepEqual(time.bars.map((b) => [b.name, b.start, b.end]), [['plan', 0, 2200], ['answer', 0, 4700]])
  assert.equal(timingOf({}, 9000), null)
  assert.equal(timingOf({ timing_ms: { first_send: 10 } }), null)
})

test('the first part of a reply goes out while the rest is being written', () => {
  const time = timingOf({
    spans: [{ name: 'answer', start_ms: 1000, end_ms: 9000 }, { name: 'send_first', start_ms: 3000, end_ms: 3400 }, { name: 'send', start_ms: 9000, end_ms: 9500 }],
    timing_ms: { answer: 8000, first_part: 3000, first_send: 3400 },
  }, 9600)
  assert.deepEqual(time.bars.map((b) => [b.name, b.start, b.end]), [['answer', 1000, 9000], ['send_first', 3000, 3400], ['send', 9000, 9500]])
  assert.equal(time.first, 3400)
  assert.equal(timingOf({ timing_ms: { first_part: 3000 } }), null, 'when the part was ready is a point in time, no step')
})

test('a step without a name in this console shows its own word', () => {
  const names = { 'timing.answer': 'Writing the answer' }
  const label = (n) => timingLabel(n, (k, a) => names[k] ?? `${k} ${a?.tool ?? ''}`.trim(), (k) => k in names, (id) => id.toUpperCase())
  assert.equal(label('answer'), 'Writing the answer')
  assert.equal(label('tool:weather.now'), 'timing.tool WEATHER.NOW')
  assert.equal(label('brand_new_step'), 'brand new step')
})
