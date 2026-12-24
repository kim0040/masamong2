// What is chosen before the setup is kept in the browser and sent once there is an instance (src/lib/prefs.svelte.ts).
import assert from 'node:assert/strict'
import test from 'node:test'
import { libJS, runesURL } from './lib-load.mjs'

const store = new Map()
globalThis.localStorage = { getItem: (k) => store.get(k) ?? null, setItem: (k, v) => void store.set(k, String(v)), removeItem: (k) => void store.delete(k) }
globalThis.window = { matchMedia: () => ({ matches: false, addEventListener() {} }) }
const element = { setAttribute() {}, removeAttribute() {}, append() {}, remove() {}, offsetHeight: 0 }
globalThis.document = { documentElement: element, head: element, body: element, createElement: () => element, createTextNode: () => element, querySelector: () => null }
globalThis.requestAnimationFrame = (fn) => void fn()

/** The module as a page that was just loaded has it. */
const page = (session, calls, saved = {}) => {
  globalThis.__session = session
  globalThis.__call = async (action, input) => {
    calls.push([action, input])
    return { ok: true, output: { prefs: action === 'admin.prefs' ? saved : {} } }
  }
  return import(runesURL(libJS('prefs.svelte.ts', [["import { call, session } from './api.svelte'", 'const call = globalThis.__call, session = globalThis.__session']])))
}

test('a choice made before the setup outlives a reload and is sent once', async () => {
  const calls = []
  let p = await page({ value: { ready: false } }, calls)
  p.setPrefs({ tips: { '/': true } })
  p.setPrefs({ theme: 'dark', home_hidden: ['usage'] })
  await p.loadPrefs()
  assert.deepEqual(calls, [], 'there is nothing to send it to')

  const session = { value: { ready: false } }
  p = await page(session, calls)
  assert.deepEqual([p.prefs.tips['/'], p.prefs.theme, p.prefs.home_hidden.length], [true, 'dark', 1], 'a reload keeps it')

  session.value = { ready: true } // the setup is done
  await p.loadPrefs()
  assert.deepEqual(calls, [['admin.prefs.set', { prefs: { tips: { '/': true }, theme: 'dark', home_hidden: ['usage'] } }], ['admin.prefs', undefined]])
  assert.equal(store.has('masamong.ui.waiting'), false)

  calls.length = 0
  p = await page({ value: { ready: true } }, calls, { theme: 'light' })
  await p.loadPrefs()
  assert.deepEqual(calls, [['admin.prefs', undefined]], 'it is not sent again')
  assert.equal(p.prefs.theme, 'light', "the server's word counts from then on")
})

test('with an instance a choice goes to the server, in one request', async () => {
  store.clear()
  const calls = []
  const p = await page({ value: { ready: true } }, calls)
  p.setPrefs({ density: 'large' })
  p.setPrefs({ sidebar: 'collapsed' })
  assert.equal(store.has('masamong.ui.waiting'), false)
  await new Promise((done) => setTimeout(done, 450))
  assert.deepEqual(calls, [['admin.prefs.set', { prefs: { density: 'large', sidebar: 'collapsed' } }]])
})

test('a browser that keeps nothing still works', async () => {
  const whole = globalThis.localStorage
  const refuse = () => {
    throw new Error('blocked')
  }
  globalThis.localStorage = { getItem: refuse, setItem: refuse, removeItem: refuse }
  try {
    const calls = []
    const session = { value: { ready: false } }
    const p = await page(session, calls)
    p.setPrefs({ theme: 'dark' })
    session.value = { ready: true }
    await p.loadPrefs()
    assert.deepEqual(calls[0], ['admin.prefs.set', { prefs: { theme: 'dark' } }])
  } finally {
    globalThis.localStorage = whole
  }
})
