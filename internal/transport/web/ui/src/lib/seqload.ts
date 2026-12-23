// "The latest answer wins": a screen that asks again before the last answer came back must not draw the
// old answer over the new one. Every place that used to count requests by hand (`const my = ++seq` …
// `if (my !== seq) return`) takes a ticket here instead.
//
//   const loads = latest()
//   async function load() {
//     const live = loads.start()          // a newer start() (or cancel()) makes this ticket stale
//     const r = await call('x.list')
//     if (!live()) return                 // an older answer arrived late: drop it
//     …
//   }

export type Ticket = () => boolean

export type Latest = {
  /** Takes a ticket. Calling it later says whether no newer ticket was taken since. */
  start: () => Ticket
  /** Makes every ticket taken so far stale without taking a new one (the screen moved on or closed). */
  cancel: () => void
  /** Runs one request: its value, or `stale` when a newer request started while it was away. */
  run: <T>(fn: () => Promise<T>) => Promise<{ stale: true } | { stale: false; value: T }>
}

export function latest(): Latest {
  let n = 0
  const start = (): Ticket => {
    const mine = ++n
    return () => mine === n
  }
  return {
    start,
    cancel: () => void n++,
    async run(fn) {
      const live = start()
      const value = await fn()
      return live() ? { stale: false, value } : { stale: true }
    },
  }
}

export type SharedLoads<T = void> = {
  /** What is being loaded now, or a new load: for a reader that takes any recent answer (a page that opens, a timer). */
  join: (load: () => Promise<T>) => Promise<T>
  /** A load that starts after this call: for a reader that asks because something changed. */
  fresh: (load: () => Promise<T>) => Promise<T>
}

/** One load at a time for a copy that several parts of the screen share. A load already on its way may have
 * read the server before the change that made somebody ask again, so its answer is not theirs: one more runs
 * after it, and everybody who asks meanwhile waits for that one. */
export function sharedLoads<T = void>(): SharedLoads<T> {
  let running: Promise<T> | null = null
  let next: Promise<T> | null = null
  // The load that began in this same step (several parts of the screen hear of one change in one step): its
  // request leaves after everything any of them knows about, so it is new enough for all of them.
  let justBegun: Promise<T> | null = null
  const begin = (load: () => Promise<T>): Promise<T> => {
    const mine = load().finally(() => {
      if (running === mine) running = null
    })
    justBegun = mine
    queueMicrotask(() => (justBegun = null))
    return (running = mine)
  }
  return {
    join: (load) => next ?? running ?? begin(load),
    fresh(load) {
      if (justBegun) return justBegun
      if (next) return next
      if (!running) return begin(load)
      const after = () => {
        next = null
        return running ?? begin(load) // one that began meanwhile began after everybody here asked
      }
      return (next = running.then(after, after))
    },
  }
}
