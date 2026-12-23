// Where one reply's time went, as bars: from the person's last message (the wait for more messages, then the turn's own
// clock) to the end. Steps that ran at once overlap, so their times added up are more than the reply took.
export type Bar = { name: string; start: number; end: number; waiting: boolean }
export type Timing = {
  bars: Bar[]
  total: number // the whole width
  first: number // when the first message could be read (0: not known)
  hold: number // the part of it before the turn began: the wait for more messages
  longest?: Bar
  placed: boolean // false: an older record that knows how long a step took and not when it ran
  waitedOn: string // the side the answer waited for: loop, planner or ''
}
type Record_ = { spans?: { name: string; start_ms: number; end_ms: number }[]; timing_ms?: Record<string, number>; waited_on?: string }

const waits = ['hold', 'queue_wait', 'change_wait']
// times that are no step of their own: a point in time, or a stretch that others are part of
const noStep = ['first_send', 'hold_first']

/** The bars of a recorded turn or of a trial reply; whole is how long it took. null: nothing was recorded. */
export function timingOf(b: Record_, whole = 0): Timing | null {
  const ms = b.timing_ms ?? {}
  const hold = ms.hold ?? 0
  const placed = !!b.spans?.length
  const bar = (name: string, start: number, end: number): Bar => ({ name, start, end, waiting: waits.includes(name) })
  let bars: Bar[]
  if (placed) {
    bars = b.spans!.map((s) => bar(s.name, hold + s.start_ms, hold + s.end_ms))
    if (hold > 0) bars.unshift(bar('hold', 0, hold))
  } else {
    bars = Object.entries(ms).filter(([name, v]) => !noStep.includes(name) && v > 0).map(([name, v]) => bar(name, 0, v))
  }
  if (!bars.length) return null
  const first = ms.first_send ? hold + ms.first_send : 0
  const total = Math.max(1, first, whole ? hold + whole : 0, ...bars.map((x) => x.end))
  const longest = bars.reduce((a, x) => (x.end - x.start > a.end - a.start ? x : a))
  return { bars, total, first, hold, longest, placed, waitedOn: b.waited_on ?? '' }
}

/** A step's name for the page; a step this console does not know yet shows its own word. */
export function timingLabel(name: string, t: (k: string, a?: Record<string, unknown>) => string, has: (k: string) => boolean, toolName: (id: string) => string): string {
  if (name.startsWith('tool:')) return t('timing.tool', { tool: toolName(name.slice(5)) })
  return has(`timing.${name}`) ? t(`timing.${name}`) : name.replace(/_/g, ' ')
}
