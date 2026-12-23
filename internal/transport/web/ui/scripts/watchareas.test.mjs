// The area fields of a room's weather warnings: an area KMA never reported brings no warnings, so the
// field says so, and offers what was probably meant.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { loadLib } from './lib-load.mjs'

const m = await loadLib('watchareas.ts')

const areas = [
  { code: 'L1030200', name: '공주시' },
  { code: 'L1999900', name: '공주시' }, // the same area under a second code
  { code: 'L1070000', name: '대구광역시' },
  { name: '먼바다' },
]
const known = m.areaIndex(areas)

test('an area is found by its name or its code', () => {
  assert.equal(known.get('대구광역시'), '대구광역시 (L1070000)')
  assert.equal(known.get('L1070000'), '대구광역시 (L1070000)')
  assert.equal(known.get('L1999900'), '공주시 (L1999900)')
  assert.equal(known.get('먼바다'), '먼바다')
  assert.equal(known.get('대구시'), undefined)
  assert.equal(m.areaIndex(undefined).size, 0)
})

test('each name is offered once', () => {
  assert.deepEqual(m.areaNames(areas), ['공주시', '대구광역시', '먼바다'])
  assert.deepEqual(m.areaNames(undefined), [])
})

const saved = { checked: true, matched: { 공주시: '공주시 (L1030200)' }, suggestions: { 공주: ['공주시'] } }
const levels = { 공주시: 4, 공주: 4, 서귀포: 3 }

test('a saved area that matches nothing is flagged with what it may mean', () => {
  assert.deepEqual(m.areaState(' 공주 ', saved, levels, known, false), { area: undefined, unknown: true, meant: ['공주시'] })
  assert.deepEqual(m.areaState('서귀포', saved, levels, known, false), { area: undefined, unknown: true, meant: [] })
  assert.deepEqual(m.areaState('공주시', saved, levels, known, false), { area: '공주시 (L1030200)', unknown: false, meant: [] })
})

test('an area not saved yet is judged when the field is left, and a match shows at once', () => {
  assert.equal(m.areaState('대구', saved, levels, known, true).unknown, false)
  assert.equal(m.areaState('대구', saved, levels, known, false).unknown, true)
  assert.equal(m.areaState('대구광역시', saved, levels, known, true).area, '대구광역시 (L1070000)')
  assert.deepEqual(m.areaState('', saved, levels, known, false), { area: undefined, unknown: false, meant: [] })
})

test('nothing is judged before the bot has seen any area', () => {
  const none = m.areaIndex([])
  assert.equal(m.areaState('공주', { checked: false, matched: {} }, levels, none, false).unknown, false)
  assert.equal(m.areaState('공주', undefined, undefined, none, false).unknown, false)
})
