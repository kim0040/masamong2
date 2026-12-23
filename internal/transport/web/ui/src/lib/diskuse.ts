// What storage.status says about the disk, picked out for the Maintenance page.

export type DiskUse = {
  database_bytes?: number
  wal_bytes?: number
  /** space deleted rows left in the database file, which new rows fill first */
  reusable_bytes?: number
  backups: { count: number; bytes: number; kinds: Record<string, { count: number; bytes: number }> }
  files: Record<string, number>
  free_bytes?: number
  /** only when the backups have a disk of their own */
  backup_free_bytes?: number
  next_backup_bytes?: number
}

/** What the database holds in plain words, by the table that counts it; the other tables hold parts of the same things. */
export const HOLDS = [
  ['messages', 'memory_observations'],
  ['pieces', 'memory_leaves'],
  ['vectors', 'memory_message_vectors'],
  ['episodes', 'channel_episode'],
  ['people', 'person_claim'],
  ['turns', 'turn_log'],
  ['calls', 'llm_calls'],
] as const

export const holds = (tables: Record<string, number>): { key: string; n: number }[] =>
  HOLDS.filter(([, table]) => tables[table] !== undefined).map(([key, table]) => ({ key, n: tables[table] }))

/** The folders beside the database and the backups, the largest first; less than 1 KB says nothing. */
export const otherFiles = (d: DiskUse): { key: string; bytes: number }[] =>
  Object.entries(d.files ?? {})
    .filter(([, n]) => n >= 1024)
    .map(([key, n]) => ({ key, bytes: n }))
    .sort((a, b) => b.bytes - a.bytes)

/** The finished backups by kind, the largest first (the copy being made has no kind yet). */
export const backupKinds = (d: DiskUse): { kind: string; count: number; bytes: number }[] =>
  Object.entries(d.backups?.kinds ?? {})
    .filter(([kind]) => kind !== '')
    .map(([kind, k]) => ({ kind, ...k }))
    .sort((a, b) => b.bytes - a.bytes)

/** Whether the next backup has no room, on the disk it would be written to. */
export const noRoom = (d: DiskUse): boolean => {
  const free = d.backup_free_bytes ?? d.free_bytes
  return free !== undefined && d.next_backup_bytes !== undefined && free < d.next_backup_bytes
}
