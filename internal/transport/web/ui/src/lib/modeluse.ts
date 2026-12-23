// What usage.models says about one model in one job, and how the page puts it in order.
export type ModelUse = {
  role: string
  model: string
  calls: number
  cost_usd: number
  prompt_tokens: number
  cached_tokens: number
  completion_tokens: number
  failed: number
  fallback: number
  p50_ms?: number
  p90_ms?: number
}
export type ModelRow = ModelUse & {
  share: number | null // of all the cost; null where nothing cost anything
  cached: number | null // of the input, read from the provider's cache; null where a call has no input to speak of
  cut: number // answers of this job that ended at the length limit; on the first row of the job only
  cutOfJob: boolean // the job has more than one model, and the records do not say whose answers were cut
}

/** One row for each model of each job: the job that cost most first, and in it the model that cost most. */
export function modelRows(models: ModelUse[], cut: Record<string, number>): ModelRow[] {
  const total = models.reduce((sum, m) => sum + m.cost_usd, 0)
  const jobs = new Map<string, { list: ModelUse[]; cost: number; calls: number }>()
  for (const m of models) {
    const job = jobs.get(m.role) ?? { list: [], cost: 0, calls: 0 }
    job.list.push(m)
    job.cost += m.cost_usd
    job.calls += m.calls
    jobs.set(m.role, job)
  }
  return [...jobs.values()]
    .sort((a, b) => b.cost - a.cost || b.calls - a.calls)
    .flatMap((job) =>
      job.list.map((m, i) => ({
        ...m,
        share: total > 0 ? m.cost_usd / total : null,
        cached: m.prompt_tokens > 0 ? m.cached_tokens / m.prompt_tokens : null,
        cut: i === 0 ? (cut[m.role] ?? 0) : 0,
        cutOfJob: job.list.length > 1,
      })),
    )
}
