import { list, record, str } from '../fields'
import type { Tone } from './kit'

/** Pure helpers of the kind overviews (kept out of kit.tsx for fast refresh). */

/** replicaTone grades ready replicas against desired. */
export function replicaTone(desired: number, ready: number): Tone {
  if (desired === 0) return 'idle'
  if (ready >= desired) return 'ok'
  return ready === 0 ? 'error' : 'warn'
}

/** n reads an integer field, 0 when absent. */
export const n = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0)

/**
 * selectorString renders a LabelSelector (matchLabels and
 * matchExpressions) in kubectl's label-selector syntax; a plain map (a
 * Service's spec.selector) works too.
 */
export function selectorString(selector: unknown): string {
  const s = record(selector)
  const hasStructure = 'matchLabels' in s || 'matchExpressions' in s
  const labels = hasStructure ? record(s.matchLabels) : s
  const parts = Object.entries(labels).map(([k, v]) => `${k}=${str(v)}`)
  for (const e of hasStructure ? list(s.matchExpressions) : []) {
    const key = str(e.key)
    const values = Array.isArray(e.values) ? e.values.map(str) : []
    const op = str(e.operator)
    if (op === 'In') parts.push(`${key} in (${values.join(',')})`)
    else if (op === 'NotIn') parts.push(`${key} notin (${values.join(',')})`)
    else if (op === 'Exists') parts.push(key)
    else if (op === 'DoesNotExist') parts.push(`!${key}`)
  }
  return parts.join(',')
}
