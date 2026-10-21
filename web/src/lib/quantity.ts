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

function trim(n: number, digits: number): string {
  return Number(n.toFixed(digits)).toString()
}

const BINARY: [string, number][] = [
  ['Ti', 2 ** 40],
  ['Gi', 2 ** 30],
  ['Mi', 2 ** 20],
  ['Ki', 2 ** 10],
]

/** formatBytes shows bytes in the largest binary unit ≥ 1, one decimal: 1.5Gi, 1007.4Gi. */
export function formatBytes(bytes: number): string {
  for (const [unit, size] of BINARY) if (bytes >= size) return `${trim(bytes / size, 1)}${unit}`
  return trim(bytes, 0)
}

/** formatCores shows cores: millicores under one core (250m), else up to two decimals (15.95). */
export function formatCores(cores: number): string {
  if (cores > 0 && cores < 1) return `${trim(cores * 1000, 0)}m`
  return trim(cores, 2)
}

/**
 * formatQuantity formats a Kubernetes quantity of resource `name` for
 * display: cores for cpu, binary bytes for memory, storage and hugepages,
 * plain numbers otherwise. Empty input is an em dash; unparsable input is
 * shown as is.
 */
export function formatQuantity(name: string, q: string): string {
  if (q.trim() === '') return '—'
  const n = parseQuantity(q)
  if (!Number.isFinite(n)) return q
  if (name === 'cpu') return formatCores(n)
  if (name === 'memory' || name === 'ephemeral-storage' || name.startsWith('hugepages-')) return formatBytes(n)
  return trim(n, 2)
}
