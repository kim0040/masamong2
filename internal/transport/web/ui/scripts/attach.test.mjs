// Disconnecting a memory block is undone from its message; a block that is gone offers no undo; a failure says so.
import { test, beforeEach } from 'node:test'
import assert from 'node:assert/strict'
import { loadLib } from './lib-load.mjs'

const calls = []
const toasts = []
let answer = { ok: true }
globalThis.__attach = {
  call: async (action, input) => (calls.push([action, input]), answer),
  toast: (kind, title, body, action) => void toasts.push({ kind, title, body, action }),
  t: (key, args) => `${key} ${JSON.stringify(args ?? {})}`,
}
const m = await loadLib('attach.ts', [
  ["import { call } from './api.svelte'", 'const { call, toast, t } = globalThis.__attach'],
  ["import { toast } from './toast.svelte'", ''],
  ["import { t } from './i18n.svelte'", ''],
])
const link = { guild_id: 'g', channel_id: 'c', block_id: 'b' }
const names = { block: '#logs', channel: '#general' }
let refreshed = 0
const refresh = () => refreshed++
beforeEach(() => {
  calls.length = toasts.length = refreshed = 0
  answer = { ok: true }
})

test('undo connects the same block to the same room again', async () => {
  assert.equal(await m.detachBlock(link, names, refresh), true)
  assert.equal(toasts[0].kind, 'ok')
  toasts[0].action.run()
  await new Promise((done) => setTimeout(done))
  assert.deepEqual(calls, [['channels.view.detach', link], ['channels.view.attach', link]])
  assert.deepEqual([toasts.length, toasts[1].kind, toasts[1].action], [2, 'ok', undefined])
  assert.equal(refreshed, 2)
})

test('a block that is gone cannot be connected again, so there is no undo', async () => {
  await m.detachBlock(link, names, refresh, true)
  assert.equal(toasts[0].action, undefined)
})

test('a failure is an error with its reason, never an undo', async () => {
  answer = { ok: false, error: { message: 'nope' } }
  assert.equal(await m.detachBlock(link, names, refresh), false)
  assert.equal(await m.attachBlock(link, names, refresh), false)
  assert.deepEqual(toasts.map((x) => [x.kind, x.body, x.action]), [['error', 'nope', undefined], ['error', 'nope', undefined]])
  assert.equal(refreshed, 2, 'the list is read again either way')
})
