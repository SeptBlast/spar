import { isAccelerator } from '@/lib/accelerators'
import { parseQuantity } from '@/lib/quantity'
import type { ResourceLine, ResourceSummary } from '@/transport/types'
import { list, record, str } from './fields'

type Totals = Map<string, number>

function add(dst: Totals, src: Totals) {
  for (const [k, v] of src) dst.set(k, (dst.get(k) ?? 0) + v)
}

/** The counted resources (base and accelerators) of one container field. */
function pick(container: Record<string, unknown>, field: 'requests' | 'limits'): Totals {
  const out: Totals = new Map()
  for (const [k, v] of Object.entries(record(record(container.resources)[field]))) {
    if (!POD_BASE.includes(k) && !isAccelerator(k)) continue
    const n = parseQuantity(str(v))
    if (Number.isFinite(n)) out.set(k, n)
  }
  return out
}

/**
 * effective is the scheduler's rule, as the backend's core.effective:
 * per resource, the larger of containers plus native sidecars, and each
 * regular init container plus the sidecars declared before it.
 */
function effective(spec: Record<string, unknown>, field: 'requests' | 'limits'): Totals {
  const total: Totals = new Map()
  for (const c of list(spec.containers)) add(total, pick(c, field))
  const sidecars: Totals = new Map()
  const peaks: Totals[] = []
  for (const c of list(spec.initContainers)) {
    if (str(c.restartPolicy) === 'Always') {
      add(sidecars, pick(c, field))
      continue
    }
    const cand = pick(c, field)
    add(cand, sidecars)
    peaks.push(cand)
  }
  add(total, sidecars)
  for (const p of peaks) for (const [k, v] of p) if (v > (total.get(k) ?? 0)) total.set(k, v)
  return total
}

const POD_BASE = ['cpu', 'memory', 'ephemeral-storage']

/**
 * podResources sums a pod spec's requests and limits into resource lines
 * for the Resources card (spec §4.9): CPU, Memory and Ephemeral storage
 * always, then every accelerator the pod requests or limits. Values are in
 * base units (cores, bytes, devices); empty when unset.
 */
export function podResources(spec: Record<string, unknown>): ResourceSummary {
  const req = effective(spec, 'requests')
  const lim = effective(spec, 'limits')
  const accel = [...new Set([...req.keys(), ...lim.keys()])].filter(isAccelerator).sort()
  const val = (m: Totals, k: string) => (m.has(k) ? String(m.get(k)) : '')
  const lines: ResourceLine[] = [...POD_BASE, ...accel].map((name) => ({
    name,
    capacity: '',
    allocatable: '',
    requested: val(req, name),
    limits: val(lim, name),
    requestedFraction: 0,
  }))
  return { lines }
}
