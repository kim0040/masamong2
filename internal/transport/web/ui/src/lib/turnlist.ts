// The list of conversations while new ones come in. A fresh first page changes what is on the screen in place: the
// pages loaded before, and the reader's place among them, stay.
export type TurnRow = { id: string; at: string }

export type Newest<T> = {
  rows: T[] // the list as it is now, without the new rows
  fresh: T[] // rows that were not in it
  gap: boolean // nothing of the list is on the page any more: rows in between are missing, so the page is the new list
}

/** page holds the newest rows, and full says that older ones follow it. A row of the list that belongs on the page and
 * is not there was deleted or matches no more; it goes, unless the reader changed it just now (keep). */
export function mergeNewest<T extends TurnRow>(rows: T[], page: T[], full: boolean, keep: ReadonlySet<string> = new Set()): Newest<T> {
  const now = new Map(page.map((r) => [r.id, r]))
  const had = new Set(rows.map((r) => r.id))
  const fresh = page.filter((r) => !had.has(r.id))
  const gap = full && rows.length > 0 && fresh.length === page.length
  const oldest = full ? (page[page.length - 1]?.at ?? '') : ''
  return {
    rows: rows.filter((r) => gap || now.has(r.id) || keep.has(r.id) || r.at < oldest).map((r) => now.get(r.id) ?? r),
    fresh,
    gap,
  }
}

/** The list with new rows at their places, newest first (the server's order: by the text of the time). */
export function withFresh<T extends TurnRow>(rows: T[], fresh: T[]): T[] {
  const news = new Set(fresh.map((r) => r.id))
  return [...fresh, ...rows.filter((r) => !news.has(r.id))].sort((a, b) => (a.at < b.at ? 1 : a.at > b.at ? -1 : 0))
}

// What the list can be narrowed to, beside the outcome, the tool and the room: one at a time. The name is in the address
// (/turns?view=correction), so a number elsewhere can link to the conversations behind it. hint: the name does not say
// enough by itself.
const signal = (kind: string) => ({ signal: kind })
export const turnViews: Record<string, { group: string; input: Record<string, string | number>; hint?: boolean }> = {
  look: { group: 'look', input: { preset: 'needs_look' }, hint: true },
  unchecked: { group: 'look', input: { kind: 'unchecked' }, hint: true },
  slow: { group: 'look', input: { min_ms: 20000 }, hint: true },
  bad: { group: 'people', input: { rated: 'bad' } },
  good: { group: 'people', input: { rated: 'good' } },
  ...Object.fromEntries(['correction', 'retag', 'recall', 'thanks', 'laugh', 'thread_declined'].map((k) => [k, { group: 'people', input: signal(k) }])),
  search: { group: 'basis', input: { kind: 'search' } },
  memory: { group: 'basis', input: { kind: 'memory' } },
  ...Object.fromEntries(['right', 'wrong', 'stale'].map((v) => [v, { group: 'mark', input: { mark: v } }])),
}

/** The key of a view's name. */
export function viewKey(view: string): string {
  const { input } = turnViews[view]
  return `turns.${input.signal ? 'implicit' : input.mark ? 'mark' : input.kind ? 'kind' : 'view'}.${view}`
}

/** The link to the conversations behind a number of the last days. */
export const turnsHref = (view: string, days: string | number) => `/turns?view=${encodeURIComponent(view)}&days=${days}`
