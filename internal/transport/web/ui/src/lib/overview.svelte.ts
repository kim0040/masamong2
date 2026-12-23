// The dashboard snapshot is shared: the top bar (bell, budget, pause) and Home read the same copy.
import { call, canLoadProtectedActions, session } from './api.svelte'
import { onLive } from './live.svelte'
import { sharedLoads } from './seqload'

export const overview = $state<{ data: any; at: number; error?: string }>({ data: null, at: 0 })
const loads = sharedLoads()
let started = false
// the dashboard snapshot is read again this often while the tab is visible (changes also arrive live)
const OVERVIEW_POLL_MS = 30_000

async function load(poll: boolean) {
  const r = await call('dashboard.overview', {}, { poll })
  if (r.ok) {
    overview.data = r.output
    overview.at = Date.now()
    overview.error = undefined
  } else overview.error = r.error?.message
}

/** Reads the snapshot again. The answer is newer than this call: after a pause the caller sees the pause, also when
 * a read was on its way already. The timer (poll) is content with that read. */
export function refreshOverview(poll = false): Promise<void> {
  if (!canLoadProtectedActions(session.value)) return Promise.resolve()
  return poll ? loads.join(() => load(true)) : loads.fresh(() => load(false))
}

/** The snapshot as a LoadState source: what Home shows while it is missing. */
export const overviewSource = {
  get data() {
    return overview.data ?? undefined
  },
  get error() {
    return overview.error ? { message: overview.error } : undefined
  },
  refresh: refreshOverview,
}

export function startOverview() {
  if (started || !canLoadProtectedActions(session.value)) return
  started = true
  void refreshOverview()
  onLive(['config', 'job', 'turn', 'runtime', 'audit', 'provider', 'discord'], () => void refreshOverview())
  setInterval(() => document.visibilityState === 'visible' && refreshOverview(true), OVERVIEW_POLL_MS)
}
