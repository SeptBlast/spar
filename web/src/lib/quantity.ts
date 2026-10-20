/** Multipliers of the Kubernetes quantity suffixes (resource.Quantity). */
const SUFFIX: Record<string, number> = {
  '': 1,
  n: 1e-9,
  u: 1e-6,
  m: 1e-3,
  k: 1e3,
  M: 1e6,
  G: 1e9,
  T: 1e12,
  P: 1e15,
  E: 1e18,
  Ki: 2 ** 10,
  Mi: 2 ** 20,
  Gi: 2 ** 30,
  Ti: 2 ** 40,
  Pi: 2 ** 50,
  Ei: 2 ** 60,
}

const RE = /^([+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?)([a-zA-Z]*)$/

/**
 * parseQuantity turns a Kubernetes quantity ("250m", "128Mi", "1.5G",
 * "1e3") into a number in base units (cores, bytes). Empty or invalid input
 * is NaN. Precision is a float's, which is plenty for sorting.
 */
export function parseQuantity(s: string): number {
  const m = RE.exec(s.trim())
  if (!m) return Number.NaN
  const mult = SUFFIX[m[2]]
  if (mult === undefined) return Number.NaN
  return Number(m[1]) * mult
}
