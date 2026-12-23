// What a press in the Lab costs, said before it: from the averages this installation has (the prices of eval.run's dry
// run). A price that is not known is never shown as nothing.
export type LabPrices = { rerank: boolean; search_usd?: number; reply_usd?: number; reply_web_usd?: number; left_usd?: number }
export type LabCost = { key: string; usd?: number; web?: number }

const mayRerank = (ranking: string) => ranking === 'auto' || ranking === 'rerank'
const spent = (p: LabPrices) => p.left_usd !== undefined && p.left_usd <= 0

/** How many of these searches may call the rerank model, which is what costs money in a search. */
export const paidSearches = (rankings: string[], prices: LabPrices): number => (prices.rerank ? rankings.filter(mayRerank).length : 0)

/** The sentence below the box for the question. rankings: one for each side that runs. */
export function pressCost(kind: 'chat' | 'search', rankings: string[], prices: LabPrices | undefined, practice: boolean): LabCost | null {
  if (practice) return { key: 'lab.cost.practice' }
  if (!prices) return null
  if (kind === 'search') {
    const paid = paidSearches(rankings, prices)
    if (!paid) return { key: 'lab.cost.search_free' }
    if (spent(prices)) return { key: 'lab.cost.search_spent' }
    return prices.search_usd ? { key: 'lab.cost.search', usd: paid * prices.search_usd } : { key: 'lab.cost.search_unknown' }
  }
  if (spent(prices)) return { key: 'lab.cost.chat_spent' }
  const sides = rankings.length
  const usd = prices.reply_usd && sides * prices.reply_usd
  const web = prices.reply_web_usd && sides * prices.reply_web_usd
  if (usd && web) return { key: 'lab.cost.chat', usd, web }
  if (usd || web) return { key: 'lab.cost.chat_one', usd: usd || web }
  return { key: 'lab.cost.chat_unknown' }
}

/** What a comparison over many questions costs at most, and whether the month has enough left for it. */
export function batchCost(questions: number, rankings: string[], prices: LabPrices | undefined, practice: boolean): LabCost & { short?: boolean } {
  const paid = prices && !practice ? questions * paidSearches(rankings, prices) : 0
  if (!prices || !paid) return { key: 'lab.cost.free' }
  const usd = prices.search_usd ? paid * prices.search_usd : undefined
  if (spent(prices) || (usd !== undefined && prices.left_usd !== undefined && usd > prices.left_usd)) return { key: 'lab.cost.short', usd: prices.left_usd, short: true }
  return usd === undefined ? { key: 'lab.cost.search_unknown' } : { key: 'lab.cost.up_to', usd }
}
