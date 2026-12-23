import { test } from 'node:test'
import assert from 'node:assert/strict'
import { modelRows } from '../src/lib/modeluse.ts'

const use = (role, model, more = {}) => ({ role, model, calls: 1, cost_usd: 0, prompt_tokens: 0, cached_tokens: 0, completion_tokens: 0, failed: 0, fallback: 0, ...more })

test('the dearest job comes first, and its models stay together', () => {
  const rows = modelRows(
    [use('planner', 'small', { cost_usd: 0.3 }), use('response', 'a', { cost_usd: 0.25 }), use('response', 'b', { cost_usd: 0.25 }), use('embed', 'e', { calls: 900 }), use('rerank', 'r')],
    { response: 4 },
  )
  assert.deepEqual(rows.map((r) => r.model), ['a', 'b', 'small', 'e', 'r'])
  assert.equal(rows[0].share.toFixed(4), '0.3125')
  assert.deepEqual(rows.map((r) => r.cut), [4, 0, 0, 0, 0], 'the cut answers of a job are said once')
  assert.deepEqual(rows.map((r) => r.cutOfJob), [true, true, false, false, false])
})

test('no share of nothing', () => {
  const [row] = modelRows([use('embed', 'local')], {})
  assert.equal(row.share, null)
  assert.equal(row.cached, null)
  assert.equal(modelRows([use('planner', 's', { prompt_tokens: 1000, cached_tokens: 250 })], {})[0].cached, 0.25)
  assert.deepEqual(modelRows([], {}), [])
})
