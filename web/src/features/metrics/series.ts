import { formatBytes, formatCores } from '@/lib/quantity'
import type { MetricsLine } from '@/transport/types'

/**
 * toAligned is uPlot's data: the times in seconds, then each series' values.
 * The backend gives every series the same step grid, with null where there is
 * no sample; uPlot draws those as gaps.
 */
export function toAligned(series: MetricsLine[]): [number[], ...(number | null)[][]] {
  return [
    series[0]?.points.map((p) => p.t / 1000) ?? [],
    ...series.map((s) => s.points.map((p) => p.v)),
  ]
}

/**
 * The samples with a gap, or the edge, on both sides: no line reaches them, so
 * they must be drawn as points. null when there are none.
 */
export function isolatedPoints(values: ArrayLike<number | null | undefined>): number[] | null {
  const out: number[] = []
  for (let i = 0; i < values.length; i++) {
    if (values[i] != null && values[i - 1] == null && values[i + 1] == null) out.push(i)
  }
  return out.length > 0 ? out : null
}

/** IEC bytes, cores (millicores under one, decimals under ten), or the plain number. */
export function formatValue(unit: string, v: number): string {
  if (unit === 'bytes') return formatBytes(v)
  if (unit === 'bytes/s') return `${formatBytes(v)}/s`
  if (unit === 'cores') return v > 0 && v < 0.01 ? `${Number((v * 1000).toPrecision(2))}m` : formatCores(v)
  if (unit === 'percent') return `${Math.round(v)}%`
  if (unit === 'celsius') return `${Math.round(v)} °C`
  if (unit === 'watts') return `${Math.round(v)} W`
  return String(v)
}

/** The legend name of a series; `fallback` names a series without labels. */
export function seriesName(labels: Record<string, string> | null, fallback: string): string {
  const gpu = labels?.gpu && labels.GPU_I_ID ? `${labels.gpu}/${labels.GPU_I_ID}` : labels?.gpu
  return labels?.container || labels?.direction || gpu || fallback
}
