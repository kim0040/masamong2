// The disk figures of the Maintenance page.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { loadLib } from './lib-load.mjs'

const m = await loadLib('diskuse.ts')
const disk = {
  database_bytes: 5000, backups: { count: 4, bytes: 90, kinds: { '': { count: 1, bytes: 7 }, auto: { count: 2, bytes: 30 }, manual: { count: 1, bytes: 53 } } },
  files: { logs: 2048, images: 0, other: 900, imports: 9000 }, free_bytes: 100, next_backup_bytes: 60,
}

test('files under 1 KB are left out, the largest comes first; the copy being made is not a kind', () => {
  assert.deepEqual(m.otherFiles(disk), [{ key: 'imports', bytes: 9000 }, { key: 'logs', bytes: 2048 }])
  assert.deepEqual(m.backupKinds(disk).map((k) => k.kind), ['manual', 'auto'])
})

test('room for the next backup is judged on the disk it is written to', () => {
  assert.equal(m.noRoom(disk), false)
  assert.equal(m.noRoom({ ...disk, backup_free_bytes: 59 }), true)
  assert.equal(m.noRoom({ ...disk, free_bytes: 59, backup_free_bytes: 500 }), false)
  assert.equal(m.noRoom({ ...disk, next_backup_bytes: undefined, free_bytes: 0 }), false)
})

test('what the database holds is counted by the main tables that exist', () => {
  assert.deepEqual(m.holds({ memory_observations: 12, memory_observation_aliases: 40, turn_log: 3 }), [{ key: 'messages', n: 12 }, { key: 'turns', n: 3 }])
})
