// "Latest answer wins": a request that was overtaken by a newer one is dropped, whatever order the
// answers come back in.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { loadLib } from './lib-load.mjs'

const { latest, sharedLoads } = await loadLib('seqload.ts')

// a promise that is settled by hand, so a test chooses the order the answers arrive in
function later() {
  let done
  const p = new Promise((resolve) => (done = resolve))
  return { p, done }
}

test('a ticket is live until a newer one is taken', () => {
  const l = latest()
  const first = l.start()
  assert.equal(first(), true)
  const second = l.start()
  assert.equal(first(), false)
  assert.equal(second(), true)
})

test('cancel makes every ticket stale and does not take one', () => {
  const l = latest()
  const a = l.start()
  l.cancel()
  assert.equal(a(), false)
  const b = l.start()
  assert.equal(b(), true)
})

test('two latests do not disturb each other', () => {
  const a = latest()
  const b = latest()
  const ta = a.start()
  b.start()
  b.start()
  assert.equal(ta(), true)
})

test('run: an old answer that arrives after a newer one is stale, in either arrival order', async () => {
  const l = latest()
  const slow = later()
  const fast = later()
  const first = l.run(() => slow.p)
  const second = l.run(() => fast.p)
  // the newer request answers first, then the older one limps in
  fast.done('new')
  slow.done('old')
  assert.deepEqual(await second, { stale: false, value: 'new' })
  assert.deepEqual(await first, { stale: true })
})

test('run: the old answer first, then the new one: only the new one counts', async () => {
  const l = latest()
  const a = later()
  const b = later()
  const first = l.run(() => a.p)
  const second = l.run(() => b.p)
  a.done('old')
  b.done('new')
  assert.deepEqual(await first, { stale: true })
  assert.deepEqual(await second, { stale: false, value: 'new' })
})

test('run: a lone request is never stale', async () => {
  const l = latest()
  assert.deepEqual(await l.run(async () => 7), { stale: false, value: 7 })
})

test('run: cancel while a request is away makes its answer stale', async () => {
  const l = latest()
  const a = later()
  const r = l.run(() => a.p)
  l.cancel()
  a.done(1)
  assert.deepEqual(await r, { stale: true })
})

// a load that records when it starts and ends when the test says so
function slowLoads() {
  const started = []
  return { started, load: () => { const l = later(); started.push(l); return l.p } }
}
const settled = async (p) => { let done = false; void p.then(() => (done = true)); for (let i = 0; i < 10; i++) await null; return done }
const nextStep = () => Promise.resolve() // what happens after this is a later step than what happened before

test('shared loads: a reader that asks because something changed waits for a load that started after it asked', async () => {
  const l = sharedLoads()
  const { started, load } = slowLoads()
  const timer = l.join(load)
  await nextStep()
  const change = l.fresh(load)
  const another = l.fresh(load)
  assert.equal(started.length, 1, 'nothing runs beside the first')
  started[0].done()
  await timer
  assert.equal(await settled(change), false, 'the load that was on its way is not the answer')
  assert.equal(started.length, 2, 'one more runs, however many asked')
  started[1].done()
  await Promise.all([change, another])
  assert.equal(started.length, 2)
})

test('shared loads: a timer takes what is on its way, and a waiting load when there is one', async () => {
  const l = sharedLoads()
  const { started, load } = slowLoads()
  const first = l.fresh(load)
  const timer = l.join(load)
  assert.equal(started.length, 1)
  await nextStep()
  const change = l.fresh(load)
  const late = l.join(load)
  started[0].done()
  await Promise.all([first, timer])
  assert.equal(await settled(late), false)
  started[1].done()
  await Promise.all([change, late])
  assert.equal(started.length, 2)
  // idle again: the next one starts at once
  const next = l.fresh(load)
  assert.equal(started.length, 3)
  started[2].done()
  await next
})

test('shared loads: parts of the screen that hear of one change in one step share one load', async () => {
  const l = sharedLoads()
  const { started, load } = slowLoads()
  const first = l.fresh(load)
  const second = l.fresh(load)
  const opened = l.join(load)
  assert.equal(started.length, 1, 'the request leaves after everything they know about')
  started[0].done()
  await Promise.all([first, second, opened])
  assert.equal(started.length, 1)
})

test('shared loads: a load that fails does not block the ones after it', async () => {
  const l = sharedLoads()
  const bad = l.fresh(() => Promise.reject(new Error('down')))
  await nextStep()
  let ran = 0
  const good = l.fresh(async () => void ran++)
  await assert.rejects(bad)
  await good
  assert.equal(ran, 1)
  await l.join(async () => void ran++)
  assert.equal(ran, 2)
})

// The modules below keep their data in Svelte state; a plain object is enough to see what they store.
globalThis.$state = (x) => x
globalThis.__sharedLoads = sharedLoads
globalThis.__latest = latest
const effects = []
globalThis.$effect = (fn) => void effects.push(fn)
const answers = []
globalThis.__call = (action, input, opts) => { const l = later(); answers.push({ action, input, opts, answer: (output) => l.done({ ok: true, output }) }); return l.p }
const api = ["import { call, canLoadProtectedActions, session } from './api.svelte'", 'const call = (...a) => globalThis.__call(...a), canLoadProtectedActions = () => true, session = {}']

test('the dashboard snapshot after a change is newer than the change', async () => {
  answers.length = 0
  const m = await loadLib('overview.svelte.ts', [api, ["import { onLive } from './live.svelte'", ''], ["import { sharedLoads } from './seqload'", 'const sharedLoads = globalThis.__sharedLoads']])
  const timer = m.refreshOverview(true)
  await nextStep()
  const change = m.refreshOverview()
  answers[0].answer({ pause: {} })
  await timer
  assert.deepEqual(m.overview.data, { pause: {} })
  assert.equal(await settled(change), false)
  assert.deepEqual(answers[1].opts, { poll: false })
  answers[1].answer({ pause: { all: true } })
  await change
  assert.deepEqual(m.overview.data, { pause: { all: true } })
})

const heard = []
const resources = () => loadLib('resource.svelte.ts', [
  ["import { untrack } from 'svelte'", 'const untrack = (fn) => fn()'],
  ["import { call, canLoadProtectedActions, session, type ActionError, type ActionResult } from './api.svelte'", 'const call = (...a) => globalThis.__call(...a), canLoadProtectedActions = () => true, session = {}'],
  ["import { onLive } from './live.svelte'", 'const onLive = (kinds, fn) => { globalThis.__heard.push(fn); return () => {} }'],
  ["import { latest, sharedLoads, type SharedLoads } from './seqload'", 'const latest = globalThis.__latest, sharedLoads = globalThis.__sharedLoads'],
])
globalThis.__heard = heard

test('parts of the screen that show the same thing share one request, and ask once more after a change', async () => {
  answers.length = 0
  effects.length = 0
  heard.length = 0
  const m = await resources()
  const page = m.resource('memory.blocks.list', () => ({}), { live: ['memory'] })
  const child = m.resource('memory.blocks.list', () => ({}), { live: ['memory'] })
  const other = m.resource('memory.blocks.list', () => ({ light: true }))
  effects.forEach((run) => run())
  assert.deepEqual(answers.map((a) => a.input), [{}, { light: true }], 'one request for each input')
  await nextStep()
  heard.forEach((change) => change()) // a change while the first answer is on its way
  answers[0].answer('before')
  await settled(Promise.resolve())
  assert.equal(page.data, undefined, 'the answer from before the change is not drawn')
  assert.equal(answers.length, 3, 'one more request for both')
  answers[2].answer('after')
  answers[1].answer('light')
  await settled(Promise.resolve())
  assert.deepEqual([page.data, child.data, other.data, page.loading], ['after', 'after', 'light', false])
  heard.forEach((change) => change())
  assert.equal(answers.length, 4, 'a later change asks at once, once')
})

test('a refresh that was overtaken ends when the data on screen is the newer one', async () => {
  answers.length = 0
  const m = await resources()
  const r = m.resource('channels.list')
  const saved = r.refresh()
  await nextStep()
  const event = r.refresh() // the change also arrives as a live event
  answers[0].answer('old')
  assert.equal(await settled(saved), false)
  assert.equal(r.data, undefined)
  answers[1].answer('new')
  await Promise.all([saved, event])
  assert.equal(r.data, 'new')
})

test('an older configuration never replaces a newer one', async () => {
  answers.length = 0
  const m = await loadLib('config.svelte.ts', [
    ["import { call, canLoadProtectedActions, session, type ActionResult } from './api.svelte'", 'const call = (...a) => globalThis.__call(...a), canLoadProtectedActions = () => true, session = {}'],
    ["import { onLive } from './live.svelte'", ''],
    ["import { toast } from './toast.svelte'", ''],
    ["import { t } from './i18n.svelte'", ''],
    ["import { latest } from './seqload'", 'const latest = globalThis.__latest'],
  ])
  const first = m.loadConfig(true)
  const second = m.loadConfig(true)
  answers[1].answer({ document: { v: 2 }, revision: 2 })
  await second
  answers[0].answer({ document: { v: 1 }, revision: 1 })
  await first
  assert.deepEqual([m.cfg.doc, m.cfg.revision], [{ v: 2 }, 2])
  // the other order: whoever waited for the first read gets the second one's document
  const third = m.loadConfig(true)
  const fourth = m.loadConfig(true)
  answers[2].answer({ document: { v: 3 }, revision: 3 })
  assert.equal(await settled(third), false)
  answers[3].answer({ document: { v: 4 }, revision: 4 })
  await Promise.all([third, fourth])
  assert.equal(m.cfg.revision, 4)
})
