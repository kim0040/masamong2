// Pause and resume: one input shape, one reading of the pause state, one answer.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { join, relative, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { loadLib } from './lib-load.mjs'

const root = fileURLToPath(new URL('../src', import.meta.url))

// every .svelte and .ts file of the console, for the "no screen builds this by hand any more" checks
function sources() {
  const out = []
  const walk = (dir) => {
    for (const e of readdirSync(dir, { withFileTypes: true })) {
      const p = join(dir, e.name)
      if (e.isDirectory()) walk(p)
      else if (/\.(svelte|ts)$/.test(e.name)) out.push([relative(root, p).split(sep).join('/'), readFileSync(p, 'utf8')])
    }
  }
  walk(root)
  return out
}

const log = []
globalThis.__call = async (action, input) => {
  log.push(['call', action, input])
  return globalThis.__answer
}
globalThis.__refresh = async () => void log.push(['refresh'])
const m = await loadLib('pause.ts', [
  ["import { call } from './api.svelte'", 'const call = (...a) => globalThis.__call(...a)'],
  ["import { refreshOverview } from './overview.svelte'", 'const refreshOverview = () => globalThis.__refresh()'],
])

test('the flag goes out as the text true or false, with the scope and the room', () => {
  assert.deepEqual(m.pauseInput(m.PAUSE_ALL, true), { scope: 'all', paused: 'true' })
  assert.deepEqual(m.pauseInput(m.PAUSE_ALL, false), { scope: 'all', paused: 'false' })
  assert.deepEqual(m.pauseInput({ scope: 'channel', guild_id: 'g1', channel_id: 'c1' }, true), { scope: 'channel', guild_id: 'g1', channel_id: 'c1', paused: 'true' })
  assert.deepEqual(m.pauseInput({ scope: 'guild', guild_id: 'g1' }, false), { scope: 'guild', guild_id: 'g1', paused: 'false' })
})

test('all-paused and what pauses a room read the overview the same way every screen needs', () => {
  assert.equal(m.allPaused(undefined), false)
  assert.equal(m.allPaused({}), false)
  assert.equal(m.allPaused({ all: { at: 'x' } }), true)
  const pause = { channels: { 'g1:c1': {} }, guilds: { g2: {} } }
  assert.equal(m.pausedBy(pause, 'g1', 'c1'), 'channel')
  assert.equal(m.pausedBy(pause, 'g1', 'c2'), '')
  // the whole server is paused: every room in it is, and resuming the room alone would change nothing
  assert.equal(m.pausedBy(pause, 'g2', 'anything'), 'guild')
  assert.equal(m.pausedBy({ guilds: { g1: {} }, channels: { 'g1:c1': {} } }, 'g1', 'c1'), 'guild')
  assert.equal(m.pausedBy(null, 'g1', 'c1'), '')
})

test('setPaused calls the Action, then reads the overview again, and says whether it worked', async () => {
  log.length = 0
  globalThis.__answer = { ok: true }
  assert.deepEqual(await m.setPaused(m.PAUSE_ALL, true), { ok: true, message: undefined })
  assert.deepEqual(log, [['call', 'runtime.pause', { scope: 'all', paused: 'true' }], ['refresh']])
})

test('a failed pause is not ok (the old palette and banner said "resumed" anyway), and the overview is still read', async () => {
  log.length = 0
  globalThis.__answer = { ok: false, error: { code: 'X', message: 'nope' } }
  assert.deepEqual(await m.setPaused(m.PAUSE_ALL, false), { ok: false, message: 'nope' })
  assert.equal(log.at(-1)[0], 'refresh')
})

test('only the pause lib calls runtime.pause', () => {
  for (const [file, text] of sources()) if (file !== 'lib/pause.ts') assert.doesNotMatch(text, /call\(\s*'runtime\.pause'/, `${file} pauses the bot itself`)
})
