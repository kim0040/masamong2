// The operations card of the disaster alerts says whether the checks work: "last check: just now" while
// none succeeds would hide that nobody is warned.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { loadLib } from './lib-load.mjs'

const m = await loadLib('disasterchecks.ts')

const ok = { status: 'ok', last_ok_at: '2026-10-01T01:00:00Z' }
const failing = (since) => ({ status: 'failing', last_ok_at: '2026-10-01T01:00:00Z', failing_since: since, last_error: 'x', last_error_at: since })
const never = { status: 'never' }
const alerts = (earthquake, warning, more = {}) => ({ enabled: true, waiting: '', warnings: true, state: { earthquake, warning }, ...more })

test('the checks work, have not run yet, or fail', () => {
  assert.deepEqual(m.checksNow(alerts(ok, ok)), { state: 'ok' })
  assert.deepEqual(m.checksNow(alerts(never, never)), { state: 'never' })
  assert.deepEqual(m.checksNow(alerts(ok, never)), { state: 'never' })
  assert.deepEqual(m.checksNow(alerts(failing('2026-10-01T01:01:00Z'), ok)), { state: 'failing', check: 'earthquake', since: '2026-10-01T01:01:00Z' })
  assert.deepEqual(m.checksNow(alerts(failing('2026-10-01T01:06:00Z'), failing('2026-10-01T01:01:00Z'))), { state: 'failing', check: 'both', since: '2026-10-01T01:01:00Z' })
})

test('a check that does not run is not judged', () => {
  const old = failing('2026-10-01T01:01:00Z')
  assert.deepEqual(m.checksNow(alerts(ok, old, { warnings: false })), { state: 'ok' })
  assert.deepEqual(m.checksNow(alerts(old, old, { waiting: 'discord_offline' })), { state: 'waiting' })
  assert.deepEqual(m.checksNow(alerts(old, old, { enabled: false })), { state: 'waiting' })
  assert.equal(m.lastFailure(alerts(ok, old, { warnings: false })), undefined)
})

test('the latest failure is shown until every check works', () => {
  const single = { status: 'ok', last_ok_at: '2026-10-01T01:00:00Z', failing_since: '2026-10-01T01:05:00Z', last_error: 'y', last_error_at: '2026-10-01T01:05:00Z' }
  assert.equal(m.lastFailure(alerts(ok, ok)), undefined)
  assert.equal(m.lastFailure(alerts(failing('2026-10-01T01:01:00Z'), single)), single)
})
