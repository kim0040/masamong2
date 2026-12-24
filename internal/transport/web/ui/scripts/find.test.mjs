// What a search box finds, and that every search box of the console finds it the same way.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { loadLib } from './lib-load.mjs'

const { finds } = await loadLib('find.ts')

test('words are found in any order and in either case, whatever spaces surround them', () => {
  const room = ['#일반', '1300000000000000001', '우리 서버']
  for (const typed of ['', '  ', '일반', ' 일반 ', '서버 일반', '우리', '0001']) assert.ok(finds(typed, ...room), typed)
  for (const typed of ['공지', '일반 공지', '일 반x']) assert.ok(!finds(typed, ...room), typed)
  assert.ok(finds('claude sonnet', 'anthropic/claude-sonnet-5.6', 'Sonnet'))
  assert.ok(finds('GENERAL', 'general'))
})

test('a text that is missing is nothing to find, and two texts do not run together', () => {
  assert.ok(finds('a', undefined, null, 'a'))
  assert.ok(!finds('null', null))
  assert.ok(!finds('ab', 'a', 'b'))
})

test('Korean is found however its letters are stored', () => {
  assert.ok(finds('일반'.normalize('NFD'), '일반'))
  assert.ok(finds('일반', '일반'.normalize('NFD')))
})

test('no page searches its list in a way of its own', () => {
  const root = new URL('../src/', import.meta.url)
  for (const file of readdirSync(root, { recursive: true, encoding: 'utf8' }).filter((f) => /\.(ts|svelte)$/.test(f) && !f.endsWith('lib/find.ts'))) {
    assert.doesNotMatch(readFileSync(new URL(file.replaceAll('\\', '/'), root), 'utf8'), /\.includes\([\w.]+(\.trim\(\))?\.toLowerCase\(\)\)/, `${file}: use finds() of lib/find.ts`)
  }
})
