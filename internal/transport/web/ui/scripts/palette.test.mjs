// The command palette finds a room by its name, its server's name or an ID; a room Discord does not name is not a bare number.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { libURL, loadLib } from './lib-load.mjs'

const p = await loadLib('palette.ts', [["from './rooms'", `from "${libURL('rooms.ts', [["from './find'", `from "${libURL('find.ts')}"`]])}"`]])
const { finds } = await loadLib('find.ts')
const w = { hidden: (t) => `hidden …${t}`, room: (t) => `room …${t}`, server: (t) => `server …${t}`, kakao: 'Kakao' }
const list = {
  guilds: [{ id: '900000000000000001', name: 'Sunday Climbers' }, { id: '900000000000000002', name: '900000000000000002' }],
  channels: [
    { guild_id: '900000000000000001', id: '700000000000000001', name: '잡담' },
    { guild_id: '900000000000000001', id: '700000000000000002', name: 'Gear-Talk' },
    { guild_id: '900000000000000002', id: '700000000000000003', name: '___hidden___' },
  ],
}

test('a room entry has the names of the room and of its server, and opens its page', () => {
  assert.deepEqual(p.roomEntries(list, w).map((r) => [r.label, r.hint, r.href]), [
    ['#잡담', 'Sunday Climbers', '/rooms/900000000000000001/700000000000000001'],
    ['#Gear-Talk', 'Sunday Climbers', '/rooms/900000000000000001/700000000000000002'],
    ['hidden …000003', 'server …000002', '/rooms/900000000000000002/700000000000000003'],
  ])
  assert.deepEqual(p.roomEntries(undefined, w), [], 'nothing before the list is here')
})

test('typed words find a room in any order, in any case, and by its ID', () => {
  const found = (typed) => p.roomEntries(list, w).filter((r) => finds(typed, r.label, r.hint, r.keywords)).map((r) => r.label)
  assert.deepEqual(found('잡담'), ['#잡담'])
  assert.deepEqual(found('gear'), ['#Gear-Talk'])
  assert.deepEqual(found('#gear'), ['#Gear-Talk'])
  assert.deepEqual(found('climbers 잡담'), ['#잡담'])
  assert.deepEqual(found('sunday'), ['#잡담', '#Gear-Talk'])
  assert.deepEqual(found('700000000000000003'), ['hidden …000003'])
  assert.deepEqual(found('climbers nothing'), [])
})

test('a room label brings its own #, so no text puts one before it', () => {
  for (const lang of ['ko', 'en', 'ja', 'es', 'zh-Hans']) {
    const texts = JSON.parse(readFileSync(new URL(`../../../../../locales/ui/${lang}.json`, import.meta.url), 'utf8'))
    for (const [key, text] of Object.entries(texts)) assert.doesNotMatch(text, /(^|[^<])#\{(name|channel|room|channel_id)\}/, `${lang} ${key}`)
  }
})
