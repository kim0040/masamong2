// What a press in the Lab costs, said before it: from the averages this installation has (the prices of eval.run's dry
// run). A price that is not known is never shown as nothing.
export type LabPrices = { rerank: boolean; search_usd?: number; reply_usd?: number; reply_web_usd?: number; left_usd?: number; min_usd: number }
export type LabCost = { key: string; usd?: number; web?: number }

// too little is left for a search with the rerank model: the automatic ranking then does without it, and one that asks
// for it by name is refused
const short = (p: LabPrices) => p.left_usd !== undefined && p.left_usd < p.min_usd

/** How many of these searches may call the rerank model, which is what costs money in a search. */
export const paidSearches = (rankings: string[], prices: LabPrices): number =>
  prices.rerank ? rankings.filter((r) => r === 'rerank' || (r === 'auto' && !short(prices))).length : 0

/** The sentence below the box for the question. rankings: one for each side that runs. */
export function pressCost(kind: 'chat' | 'search', rankings: string[], prices: LabPrices | undefined, practice: boolean): LabCost | null {
  if (practice) return { key: 'lab.cost.practice' }
  if (!prices) return null
  if (kind === 'search') {
    if (prices.rerank && short(prices) && rankings.some((r) => r === 'auto' || r === 'rerank')) return { key: rankings.includes('rerank') ? 'lab.cost.search_short' : 'lab.cost.search_spent' }
    const paid = paidSearches(rankings, prices)
    if (!paid) return { key: 'lab.cost.search_free' }
    return prices.search_usd ? { key: 'lab.cost.search', usd: paid * prices.search_usd } : { key: 'lab.cost.search_unknown' }
  }
  if (prices.left_usd !== undefined && prices.left_usd <= 0) return { key: 'lab.cost.chat_spent' }
  const sides = rankings.length
  const usd = prices.reply_usd && sides * prices.reply_usd
  const web = prices.reply_web_usd && sides * prices.reply_web_usd
  if (usd && web) return { key: 'lab.cost.chat', usd, web }
  if (usd || web) return { key: 'lab.cost.chat_one', usd: usd || web }
  return { key: 'lab.cost.chat_unknown' }
}

/** What a comparison over many questions costs at most, and whether the month has enough left for it. null: not known yet. */
export function batchCost(questions: number, rankings: string[], prices: LabPrices | undefined, practice: boolean): (LabCost & { short?: boolean }) | null {
  if (!prices && !practice) return null
  const paid = prices && !practice ? questions * paidSearches(rankings, prices) : 0
  if (!prices || !paid) return { key: 'lab.cost.free' }
  const usd = prices.search_usd ? paid * prices.search_usd : undefined
  if (prices.left_usd !== undefined && prices.left_usd < Math.max(usd ?? 0, prices.min_usd)) return { key: 'lab.cost.short', usd: prices.left_usd, short: true }
  return usd === undefined ? { key: 'lab.cost.search_unknown' } : { key: 'lab.cost.up_to', usd }
}
