// A resource (src/lib/resource.svelte.ts) is how nearly every page reads the service. These tests run it on Svelte's
// own runtime and count what it asks for.
import assert from 'node:assert/strict'
import test from 'node:test'
import { browserSvelte, libJS, libURL, runesURL } from './lib-load.mjs'

globalThis.document ??= { visibilityState: 'visible', addEventListener() {} }
const { flushSync } = await import(browserSvelte)
const page = await import(runesURL(`
  export const input = $state({ value: {} })
  export function show(parts) { let shown; const leave = $effect.root(() => { shown = parts() }); return [shown, leave] }`))
const apiURL = runesURL(`
  export const session = $state({ value: { authenticated: true } })
  export const canLoadProtectedActions = (v) => !!v?.authenticated
  export const call = (action, input) => new Promise((answer) => globalThis.__asked.push({ action, input, answer }))`)
const liveURL = runesURL(`export const onLive = (_, fn) => { globalThis.__told.add(fn); return () => globalThis.__told.delete(fn) }`)
const { session } = await import(apiURL)
const { resource } = await import(runesURL(libJS('resource.svelte.ts', [
  ["from './api.svelte'", `from "${apiURL}"`],
  ["from './live.svelte'", `from "${liveURL}"`],
  ["from './seqload'", `from "${libURL('seqload.ts')}"`],
])))

globalThis.__told = new Set()
/** Lets everything that was started go on, and gives back what was asked for since the last time. */
async function asked() {
  for (let i = 0; i < 5; i++) {
    flushSync()
    await new Promise((r) => setImmediate(r))
  }
  return globalThis.__asked.splice(0)
}
globalThis.__asked = []
const answer = (requests, output) => requests.forEach((q) => q.answer({ ok: true, output }))
const change = () => [...globalThis.__told].forEach((fn) => fn())

test('a page that opens asks for each thing once', async () => {
  const [r, leave] = page.show(() => resource('rooms.once'))
  const first = await asked()
  assert.equal(first.length, 1)
  assert.equal(r.loading, true)
  answer(first, { n: 1 })
  assert.equal((await asked()).length, 0, 'the answer itself asked again')
  assert.deepEqual([r.data, r.loading], [{ n: 1 }, false])
  leave()
})

test('another question asks again, once', async () => {
  page.input.value = { room: 'a' }
  const [r, leave] = page.show(() => resource('rooms.input', () => page.input.value))
  answer(await asked(), { n: 'a' })
  await asked()
  page.input.value = { room: 'b' }
  const second = await asked()
  assert.deepEqual(second.map((q) => q.input), [{ room: 'b' }])
  answer(second, { n: 'b' })
  assert.equal((await asked()).length, 0)
  assert.deepEqual(r.data, { n: 'b' })
  leave()
})

test('nothing is asked before signing in, and once after it', async () => {
  session.value = { authenticated: false }
  const [r, leave] = page.show(() => resource('rooms.signin'))
  assert.equal((await asked()).length, 0)
  session.value = { authenticated: true }
  const first = await asked()
  assert.equal(first.length, 1)
  answer(first, { n: 1 })
  assert.equal((await asked()).length, 0)
  assert.deepEqual(r.data, { n: 1 })
  leave()
})

test('two parts that show the same share the request, also after a change', async () => {
  const [parts, leave] = page.show(() => [resource('rooms.shared', () => ({}), { live: ['config'] }), resource('rooms.shared', () => ({}), { live: ['config'] })])
  const first = await asked()
  assert.equal(first.length, 1)
  answer(first, { n: 1 })
  assert.equal((await asked()).length, 0)
  change()
  const second = await asked()
  assert.equal(second.length, 1)
  answer(second, { n: 2 })
  await asked()
  assert.deepEqual(parts.map((r) => r.data.n), [2, 2])
  leave()
})

test('coming back shows the last answer at once and asks once', async () => {
  const [, away] = page.show(() => resource('rooms.back'))
  answer(await asked(), { n: 1 })
  await asked()
  away()
  const [r, leave] = page.show(() => resource('rooms.back'))
  flushSync()
  assert.deepEqual([r.data, r.loading], [{ n: 1 }, false])
  const again = await asked()
  assert.equal(again.length, 1)
  answer(again, { n: 2 })
  assert.equal((await asked()).length, 0)
  assert.deepEqual(r.data, { n: 2 })
  leave()
})
