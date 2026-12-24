/** Whether what somebody typed into a search box finds these texts. Every typed word has to be in one of them, in any
 * order; capitals do not count, nor do the spaces around it (a phone's keyboard adds one after a word). */
export function finds(typed: string, ...texts: (string | null | undefined)[]): boolean {
  const words = typed.normalize('NFC').toLowerCase().split(/\s+/).filter(Boolean)
  if (!words.length) return true
  const text = texts.map((x) => x ?? '').join('\n').normalize('NFC').toLowerCase()
  return words.every((w) => text.includes(w))
}
