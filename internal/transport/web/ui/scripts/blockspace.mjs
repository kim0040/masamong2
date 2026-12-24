// Svelte leaves out the space right after the opening of a block and right before its end ({#if x} · more {/if}): what
// is in the block is then drawn without a space beside what stands around it. Written {' '}, the space stays.
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

const tags = /\{(#if|#each|:else|\/if|\/each)\b/g

// lostSpaces are the places of a component's source at which such a space would have been seen: [position, line].
export function lostSpaces(source) {
  const found = []
  const lost = (at) => found.push([at, source.slice(0, at).split('\n').length])
  for (const m of source.matchAll(tags)) {
    let depth = 0
    let end = m.index
    for (; end < source.length; end++) {
      if (source[end] === '{') depth++
      else if (source[end] === '}' && --depth === 0) break
    }
    const before = source.slice(Math.max(0, m.index - 2), m.index)
    const after = source.slice(end + 1, end + 3)
    if (m[1].startsWith('/')) {
      if (/^\S $/.test(before) && /^\S/.test(after) && after !== '</') lost(m.index - 1)
    } else if (/^ \S/.test(after) && (m[1] === ':else' || /\S$/.test(before))) lost(end + 1)
  }
  return found
}

export function components(folder) {
  return readdirSync(folder, { recursive: true, encoding: 'utf8' })
    .filter((name) => name.endsWith('.svelte'))
    .map((name) => ({ name, source: readFileSync(join(folder, name), 'utf8') }))
}
