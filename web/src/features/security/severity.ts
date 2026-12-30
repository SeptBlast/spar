import type { Severity, SeverityCounts, TrivyReport } from '@/transport/types'

export const SEVERITIES: Severity[] = ['critical', 'high', 'medium', 'low']

export const SEVERITY_CLASS: Record<string, string> = {
  critical: 'bg-status-error/20 text-status-error',
  high: 'bg-status-error/10 text-status-error',
  medium: 'bg-status-warn/15 text-status-warn',
  low: 'bg-muted text-muted-foreground',
  unknown: 'bg-muted text-muted-foreground',
}

export const COUNT_KEYS = ['critical', 'high', 'medium', 'low', 'unknown'] as const

/** Reports that share a workload or an image. */
export interface ReportGroup {
  key: string
  namespace: string
  /** The workload's kind; empty for an image group. */
  kind: string
  name: string
  counts: SeverityCounts
  reports: TrivyReport[]
}

/**
 * groupReports gathers reports per workload, or per image (vulnerability
 * reports only carry one), worst first. An image's counts are of one scan of
 * it, not summed over the workloads that run it.
 */
export function groupReports(reports: TrivyReport[], by: 'workload' | 'image'): ReportGroup[] {
  const groups = new Map<string, ReportGroup>()
  for (const r of reports) {
    if (by === 'image' && !r.image) continue
    const key = by === 'image' ? r.image : `${r.ref.namespace}/${r.workloadKind}/${r.workloadName}`
    let g = groups.get(key)
    if (!g) {
      g = {
        key,
        namespace: by === 'image' ? '' : r.ref.namespace,
        kind: by === 'image' ? '' : r.workloadKind,
        name: by === 'image' ? r.image : r.workloadName,
        counts: { critical: 0, high: 0, medium: 0, low: 0, unknown: 0 },
        reports: [],
      }
      groups.set(key, g)
    }
    g.reports.push(r)
    for (const k of COUNT_KEYS) g.counts[k] = by === 'image' ? Math.max(g.counts[k], r.counts[k]) : g.counts[k] + r.counts[k]
  }
  const worst = (a: ReportGroup, b: ReportGroup) => {
    for (const k of COUNT_KEYS) if (a.counts[k] !== b.counts[k]) return b.counts[k] - a.counts[k]
    return a.key.localeCompare(b.key)
  }
  return [...groups.values()].sort(worst)
}
