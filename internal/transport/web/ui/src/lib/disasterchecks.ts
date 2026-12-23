// How the disaster alerts' own checks are doing (disasters.alerts), for the operations card of the tool.

export type DisasterCheck = {
  /** ok: the last success is recent; failing: it is not, and the check keeps failing; never: it has not run yet */
  status: 'never' | 'ok' | 'failing'
  last_ok_at?: string
  failing_since?: string
  last_error?: string
  last_error_at?: string
  error_class?: string
}

export type DisasterChecks = {
  enabled: boolean
  /** why nothing is checked, '' while the checks run */
  waiting: string
  /** whether weather warnings are checked too */
  warnings: boolean
  state: { earthquake: DisasterCheck; warning: DisasterCheck }
}

/** The checks in one word, and for failing ones which (attention.check.*) and since when. */
export function checksNow(d: DisasterChecks): { state: 'waiting' | 'never' | 'ok' | 'failing'; check?: 'earthquake' | 'warning' | 'both'; since?: string } {
  if (!d.enabled || d.waiting) return { state: 'waiting' }
  const names = checkNames(d)
  const failing = names.filter((n) => d.state[n].status === 'failing')
  if (failing.length) {
    const since = failing.map((n) => d.state[n].failing_since ?? '').sort()[0]
    return { state: 'failing', check: failing.length > 1 ? 'both' : failing[0], since }
  }
  return { state: names.some((n) => d.state[n].status === 'never') ? 'never' : 'ok' }
}

/** The checks that run. */
export const checkNames = (d: DisasterChecks): ('earthquake' | 'warning')[] => (d.warnings ? ['earthquake', 'warning'] : ['earthquake'])

/** The latest failure of the rows of failures under way; none once every check works. */
export function lastFailure(d: DisasterChecks): DisasterCheck | undefined {
  return checkNames(d)
    .map((n) => d.state[n])
    .filter((c) => c.last_error)
    .sort((a, b) => (b.last_error_at ?? '').localeCompare(a.last_error_at ?? ''))[0]
}
