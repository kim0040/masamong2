// Saving settings (src/lib/config.svelte.ts): two controls changed one right after the other are both saved.
import assert from 'node:assert/strict'
import test from 'node:test'
import { libJS, libURL, runesURL } from './lib-load.mjs'

/** A server that refuses a change made on another revision than its own, as config.patch does. */
function server() {
  const s = { revision: 7, room: { shape: 'plain', start: 'whole' }, toasts: [], patches: 0, failNext: false }
  s.call = async (action, input, opts) => {
    await new Promise((done) => setTimeout(done, 5))
    if (action === 'config.document') return { ok: true, output: { document: { ...s.room }, defaults: {}, schema: null, revision: s.revision } }
    s.patches++
    if (s.failNext) {
      s.failNext = false
      throw new Error('no connection')
    }
    if (opts.base_revision !== s.revision) return { ok: false, error: { code: 'CONFIG_CONFLICT' } }
    for (const op of input.ops) s.room[op.path[0]] = op.value
    return { ok: true, output: { revision: ++s.revision } }
  }
  return s
}

const load = async (s) => {
  globalThis.__server = s
  const m = await import(runesURL(libJS('config.svelte.ts', [
    ["import { call, canLoadProtectedActions, session, type ActionResult } from './api.svelte'", 'const call = globalThis.__server.call, canLoadProtectedActions = () => true, session = { value: {} }\ntype ActionResult = any'],
    ["import { onLive } from './live.svelte'", 'const onLive = () => {}'],
    ["import { toast } from './toast.svelte'", 'const toast = (...a) => void globalThis.__server.toasts.push(a[0])'],
    ["import { t } from './i18n.svelte'", 'const t = (k) => k'],
    ["from './seqload'", `from "${libURL('seqload.ts')}"`],
  ])))
  await m.loadConfig()
  return m
}

test('changes that follow each other quickly are all saved', async () => {
  const s = server(), { patchConfig, cfg } = await load(s)
  const both = await Promise.all([patchConfig([{ path: ['shape'], value: 'bubbles' }]), patchConfig([{ path: ['start'], value: 'early' }])])
  assert.deepEqual([both.map((r) => r.ok), s.room, s.toasts], [[true, true], { shape: 'bubbles', start: 'early' }, ['ok', 'ok']])
  assert.deepEqual([cfg.revision, cfg.doc.start], [9, 'early'])
})

test('a form still learns that somebody else changed the settings meanwhile', async () => {
  const s = server(), { patchConfig } = await load(s)
  const [, form] = await Promise.all([patchConfig([{ path: ['shape'], value: 'bubbles' }]), patchConfig([{ path: ['start'], value: 'early' }], { base: 7 })])
  assert.deepEqual([form.error?.code, s.room.start, s.toasts], ['CONFIG_CONFLICT', 'whole', ['ok', 'warn']])
})

test('a change goes through when the settings moved on in another place', async () => {
  const s = server(), { patchConfig, cfg } = await load(s)
  Object.assign(s, { revision: 9 }) // a key was saved: this page has not heard of it yet
  s.room.token = 'kept in the keychain'
  const r = await patchConfig([{ path: ['start'], value: 'early' }])
  assert.deepEqual([r.ok, s.room, cfg.revision, s.toasts], [true, { shape: 'plain', start: 'early', token: 'kept in the keychain' }, 10, ['ok']])
})

test('a change is held back when the same place was changed elsewhere, or is gone', async () => {
  const s = server()
  s.room.rooms = { a: { log: true } }
  const { patchConfig } = await load(s)
  Object.assign(s, { revision: 9 })
  s.room.start = 'later'
  assert.equal((await patchConfig([{ path: ['start'], value: 'early' }])).error?.code, 'CONFIG_CONFLICT')
  Object.assign(s, { revision: 11 })
  s.room.rooms = {} // the room was removed: a change of it must not bring half of it back
  assert.equal((await patchConfig([{ path: ['rooms', 'a', 'log'], value: false }])).error?.code, 'CONFIG_CONFLICT')
  assert.deepEqual([s.room.start, s.room.rooms, s.toasts, s.patches], ['later', {}, ['warn', 'warn'], 2])
})

test('a change that failed does not hold back the next one', async () => {
  const s = server(), { patchConfig } = await load(s)
  s.failNext = true
  const [first, next] = await Promise.allSettled([patchConfig([{ path: ['shape'], value: 'bubbles' }]), patchConfig([{ path: ['start'], value: 'early' }])])
  assert.deepEqual([first.status, next.value?.ok, s.room], ['rejected', true, { shape: 'plain', start: 'early' }])
})
