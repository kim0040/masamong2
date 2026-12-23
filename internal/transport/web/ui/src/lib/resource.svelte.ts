// Cached Action reads (stale-while-revalidate): returning to a page shows the last data instantly and
// refreshes in the background, so navigation never flashes an empty screen. Parts of the screen that show the
// same Action with the same input share one request.
import { untrack } from 'svelte'
import { call, canLoadProtectedActions, session, type ActionError, type ActionResult } from './api.svelte'
import { onLive } from './live.svelte'
import { latest, sharedLoads, type SharedLoads } from './seqload'

const cache = new Map<string, any>()
const asked = new Map<string, SharedLoads<ActionResult>>()
function shared(key: string): SharedLoads<ActionResult> {
  let s = asked.get(key)
  if (!s) asked.set(key, (s = sharedLoads<ActionResult>()))
  return s
}

// Resources on screen whose last refresh failed while they still show older data. Banners.svelte reads
// this to say so once, for every page, instead of each page drawing its own strip.
const staleOnes = new Set<{ refresh: () => Promise<void> }>()
export const staleResources = $state({ count: 0 })
export const refreshStale = () => Promise.all([...staleOnes].map((r) => r.refresh()))

export type Resource<T> = {
  readonly data: T | undefined
  readonly error: ActionError | undefined
  readonly loading: boolean
  readonly stale: boolean
  refresh: () => Promise<void>
}

/** Use inside a component: const r = resource('tools.list', () => ({}), { live: ['config'] }) */
export function resource<T = any>(action: string, input: () => Record<string, unknown> = () => ({}), opts: { live?: string[]; poll?: number } = {}): Resource<T> {
  const s = $state<{ data: T | undefined; error: ActionError | undefined; loading: boolean; stale: boolean }>({
    data: undefined,
    error: undefined,
    loading: true,
    stale: false,
  })
  let key = ''
  const loads = latest()
  let newest: Promise<void> | undefined
  // whoever waits for a refresh gets the data on screen, not only the end of a request whose answer was dropped
  const load = (how: 'join' | 'fresh', poll = false): Promise<void> => (newest = read(how, poll))
  async function read(how: 'join' | 'fresh', poll: boolean) {
    if (!canLoadProtectedActions(session.value)) {
      s.loading = false
      s.error = undefined
      return
    }
    const inp = input()
    key = action + JSON.stringify(inp)
    if (cache.has(key)) {
      s.data = cache.get(key)
      s.loading = false
    } else if (s.data === undefined) s.loading = true
    const live = loads.start()
    const r = await shared(key)[how](() => call(action, inp, { poll }))
    if (!live()) return newest
    s.loading = false
    if (r.ok) {
      s.data = r.output as T
      s.error = undefined
      s.stale = false
      cache.set(key, r.output)
    } else {
      s.error = r.error
      s.stale = s.data !== undefined
    }
  }
  $effect(() => {
    // What it asks for and whether it may ask decide when it loads. Loading itself looks at s.data: were that seen
    // here, the first answer would start a second load of the same thing.
    canLoadProtectedActions(session.value)
    input()
    untrack(() => void load('join'))
  })
  $effect(() => {
    if (!opts.live?.length) return
    return onLive(opts.live, () => void load('fresh'))
  })
  $effect(() => {
    if (!opts.poll) return
    const id = setInterval(() => document.visibilityState === 'visible' && load('join', true), opts.poll)
    return () => clearInterval(id)
  })
  const self = {
    get data() {
      return s.data
    },
    get error() {
      return s.error
    },
    get loading() {
      return s.loading
    },
    get stale() {
      return s.stale
    },
    refresh: () => load('fresh'),
  }
  $effect(() => {
    if (!s.stale) return
    staleOnes.add(self)
    staleResources.count = staleOnes.size
    return () => {
      staleOnes.delete(self)
      staleResources.count = staleOnes.size
    }
  })
  return self
}
