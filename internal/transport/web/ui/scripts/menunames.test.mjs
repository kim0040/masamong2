import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const langs = ['ko', 'en', 'ja', 'es', 'zh-Hans']
const read = (path) => JSON.parse(readFileSync(new URL(`../../../../../locales/${path}`, import.meta.url), 'utf8'))
// console and chat messages together
const texts = Object.fromEntries(langs.map((l) => [l, { ...read(`${l}.json`), ...read(`ui/${l}.json`) }]))
const nav = (l) => new Map(Object.entries(texts[l]).filter(([k]) => k.startsWith('nav.')).map(([k, v]) => [v, k]))

// Korean puts a menu name in square brackets. These brackets hold something else: a menu or a button at Discord, a
// button of the same page, a tool, a tab inside a page, or a heading in a fortune.
const notMenus = [
  'discord.check_refused', 'room.perms_fix', 'setup.discord.content_blocked', 'setup.discord.content_off', 'setup.discord.how1', 'setup.discord.how2', 'setup.discord.how3',
  'setup.discord.invite_hint', 'setup.room.hidden', 'setup.room.id_hint', 'setup.room.memory', 'tool.desc.search.web', 'tour.room.1.body',
]
const bracketed = Object.entries(texts.ko)
  .filter(([k]) => !notMenus.includes(k) && !k.startsWith('fortune.'))
  .flatMap(([k, v]) => [...v.matchAll(/\[([^\]{}]+)\]/g)].map((m) => [k, m[1]]))

test('every menu name quoted in a message is one the navigation shows', () => {
  assert.ok(bracketed.length >= 10, 'the Korean messages quote menus')
  assert.deepEqual(bracketed.filter(([, name]) => !nav('ko').has(name)), [])
})

test('the other languages name the same menu as the Korean message does', () => {
  const wrong = []
  for (const [key, name] of bracketed) {
    const page = nav('ko').get(name)
    if (!page) continue
    for (const l of langs.slice(1)) {
      if (!texts[l][key]?.toLowerCase().includes(texts[l][page].toLowerCase())) wrong.push([l, key, texts[l][page]])
    }
  }
  assert.deepEqual(wrong, [])
})
