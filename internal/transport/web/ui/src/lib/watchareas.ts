// The KMA areas the bot has seen in warnings (disasters.alerts with areas: true), for the area fields of
// a room: what to offer while someone types, and whether what they typed is one of them.

export type KnownArea = { code?: string; name: string }

/** A room's watch_areas: what the server found for the saved areas. */
export type SavedAreas = { checked?: boolean; matched?: Record<string, string>; suggestions?: Record<string, string[]> }

/** Every known name and code → the area as the server labels a match, "name (code)". */
export function areaIndex(areas: KnownArea[] | undefined): Map<string, string> {
  const index = new Map<string, string>()
  for (const { code, name } of areas ?? []) {
    const label = code ? `${name} (${code})` : name
    if (!index.has(name)) index.set(name, label)
    if (code) index.set(code, label)
  }
  return index
}

/** The names to offer, each once. Names, not codes: a code changes when KMA merges areas. */
export const areaNames = (areas: KnownArea[] | undefined): string[] => [...new Set((areas ?? []).map((a) => a.name))]

/** How one area field stands: the KMA area it matches (`area`), or that it matches none (`unknown`) with
 * the areas it may mean (`meant`). A field someone is typing in is not judged until they leave it. */
export function areaState(region: string, saved: SavedAreas | undefined, levels: Record<string, number> | undefined, known: Map<string, string>, typing: boolean): { area?: string; unknown: boolean; meant: string[] } {
  const key = region.trim()
  const isSaved = !!saved?.checked && Object.hasOwn(levels ?? {}, key)
  const area = (isSaved ? saved.matched?.[key] : undefined) ?? known.get(key)
  const unknown = !!key && !area && (isSaved || (known.size > 0 && !typing))
  return { area, unknown, meant: unknown && isSaved ? (saved.suggestions?.[key] ?? []) : [] }
}
