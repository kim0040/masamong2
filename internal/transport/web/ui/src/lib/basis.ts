// What an answer rested on, said in one line when nothing was looked up for it: such an answer looks as sure as any
// other, and the record of it would only be silent about it.
export type Basis = {
  bare: boolean // nothing was looked up: no memory was found, no tool gave anything, no picture was read
  memory: 'none_found' | 'not_searched' | 'off' | 'unavailable' // why no memory is there
  tools: 'answered' | 'no_tools' | 'error' | 'prefilter' | 'none' // why no tool ran, where the record knows it
  room: { episodes: number; topics: number; people: number } | null // the room's own memory, given beside the search
}
type Turn = { outcome: string; body?: Record<string, any> }

// memory_state is what was decided about the memory, rag_state what became of the search
function memoryOf(b: Record<string, any>): Basis['memory'] {
  if (b.memory_state === 'blocked_disabled') return 'off'
  if (b.memory_state !== 'search') return 'not_searched'
  return b.rag_state === 'memory_unavailable' ? 'unavailable' : 'none_found'
}
const stops = ['answered', 'no_tools', 'error', 'prefilter']

/** null: the turn has no answer, or its record keeps no words to say it of. */
export function basisOf(turn: Turn): Basis | null {
  const b = turn.body ?? {}
  if (turn.outcome !== 'answered' || !b.answer) return null
  const m = b.room_memory
  const room = m && (m.episodes?.length || m.topics || m.cards) ? { episodes: m.episodes?.length ?? 0, topics: m.topics ?? 0, people: m.cards ?? 0 } : null
  const seen = !!b.vision && b.vision.mode !== 'skipped'
  return {
    // what the search found and the room's own memory already said is not listed again: it was found all the same
    bare: !b.hits?.length && !b.tools?.length && !seen && b.rag_state !== 'room_memory',
    memory: memoryOf(b),
    tools: stops.includes(b.tool_loop?.stop) ? b.tool_loop.stop : 'none',
    room,
  }
}
