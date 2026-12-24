// The guide links of the console lead to pages that exist.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { existsSync, readdirSync } from 'node:fs'
import { loadLib } from './lib-load.mjs'

const wiki = new URL('../../../../../docs/wiki/', import.meta.url)
const { guide } = await loadLib('guide.ts')

test('the guide opens in Korean for a Korean console and in English for the others', () => {
  assert.equal(decodeURIComponent(guide('start', 'ko')), 'https://github.com/kim0040/masamong2/wiki/빠른-시작')
  for (const lang of ['en', 'ja', 'es', 'zh-Hans']) assert.equal(guide('start', lang), 'https://github.com/kim0040/masamong2/wiki/Quick-Start')
})

test('every page the console links to is a page of the wiki', { skip: !existsSync(wiki) && 'the documents are not here' }, () => {
  const have = new Set(readdirSync(wiki).map((f) => f.normalize('NFC')))
  for (const page of ['home', 'start', 'discord']) for (const lang of ['ko', 'en']) {
    const name = decodeURIComponent(guide(page, lang).split('/').pop()).normalize('NFC')
    assert.ok(have.has(name + '.md'), name)
  }
})
