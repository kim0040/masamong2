import { test } from 'node:test'
import assert from 'node:assert/strict'
import { batchCost, pressCost } from '../src/lib/labcost.ts'

const prices = { rerank: true, search_usd: 0.0013, reply_usd: 0.002, reply_web_usd: 0.0127, left_usd: 5, min_usd: 0.02 }

test('a search costs what its rerank calls cost', () => {
  assert.deepEqual(pressCost('search', ['auto'], prices, false), { key: 'lab.cost.search', usd: 0.0013 })
  assert.deepEqual(pressCost('search', ['auto', 'rerank'], prices, false), { key: 'lab.cost.search', usd: 0.0026 })
  assert.deepEqual(pressCost('search', ['hybrid', 'heuristic'], prices, false), { key: 'lab.cost.search_free' })
  assert.deepEqual(pressCost('search', ['rerank'], { ...prices, rerank: false }, false), { key: 'lab.cost.search_free' })
  assert.deepEqual(pressCost('search', ['rerank'], { rerank: true, min_usd: 0.02 }, false), { key: 'lab.cost.search_unknown' })
})

test('with next to nothing left a search does without the rerank model, or does not start', () => {
  for (const left_usd of [0.01, 0]) {
    assert.deepEqual(pressCost('search', ['auto'], { ...prices, left_usd }, false), { key: 'lab.cost.search_spent' })
    assert.deepEqual(pressCost('search', ['auto', 'rerank'], { ...prices, left_usd }, false), { key: 'lab.cost.search_short' })
    assert.deepEqual(pressCost('search', ['hybrid'], { ...prices, left_usd }, false), { key: 'lab.cost.search_free' })
    assert.deepEqual(pressCost('search', ['auto', 'rerank'], { ...prices, rerank: false, left_usd }, false), { key: 'lab.cost.search_free' }, 'no such model is set up')
    assert.deepEqual(batchCost(3, ['auto', 'hybrid'], { ...prices, left_usd }, false), { key: 'lab.cost.free' })
    assert.deepEqual(batchCost(3, ['rerank'], { rerank: true, min_usd: 0.02, left_usd }, false), { key: 'lab.cost.short', usd: left_usd, short: true }, 'nobody knows the price')
  }
})

test('a reply costs more with a web search, and twice with two sides', () => {
  assert.deepEqual(pressCost('chat', ['auto'], prices, false), { key: 'lab.cost.chat', usd: 0.002, web: 0.0127 })
  assert.deepEqual(pressCost('chat', ['auto', 'hybrid'], prices, false), { key: 'lab.cost.chat', usd: 0.004, web: 0.0254 })
  assert.deepEqual(pressCost('chat', ['auto'], { rerank: true, reply_web_usd: 0.01, min_usd: 0.02 }, false), { key: 'lab.cost.chat_one', usd: 0.01 })
  assert.deepEqual(pressCost('chat', ['auto'], { rerank: true, min_usd: 0.02 }, false), { key: 'lab.cost.chat_unknown' })
  assert.deepEqual(pressCost('chat', ['auto'], { ...prices, left_usd: 0 }, false), { key: 'lab.cost.chat_spent' })
})

test('practice costs nothing, and nothing is said before the prices are known', () => {
  assert.deepEqual(pressCost('chat', ['auto'], prices, true), { key: 'lab.cost.practice' })
  assert.equal(pressCost('chat', ['auto'], undefined, false), null)
  assert.equal(batchCost(40, ['auto', 'rerank'], undefined, false), null)
  assert.deepEqual(batchCost(40, ['auto', 'rerank'], prices, true), { key: 'lab.cost.free' })
})

test('a comparison says the most it can cost and does not start without the money', () => {
  const most = batchCost(40, ['auto', 'rerank'], prices, false)
  assert.equal(most.key, 'lab.cost.up_to')
  assert.equal(most.usd.toFixed(3), '0.104')
  assert.deepEqual(batchCost(40, ['hybrid', 'heuristic'], prices, false), { key: 'lab.cost.free' })
  assert.deepEqual(batchCost(40, ['auto', 'rerank'], { ...prices, left_usd: 0.05 }, false), { key: 'lab.cost.short', usd: 0.05, short: true })
  assert.deepEqual(batchCost(3, ['rerank'], { rerank: true, min_usd: 0.02 }, false), { key: 'lab.cost.search_unknown' })
})
