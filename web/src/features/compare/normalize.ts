import { parse, stringify } from 'yaml'

const LAST_APPLIED = 'kubectl.kubernetes.io/last-applied-configuration'
const VOLATILE_METADATA = ['managedFields', 'resourceVersion', 'uid', 'creationTimestamp', 'generation', 'selfLink']

function sortKeys(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(sortKeys)
  if (v && typeof v === 'object') {
    return Object.fromEntries(
      Object.keys(v)
        // Code-unit order, as the default sort: locale-independent, so both
        // sides of a diff sort the same on any machine.
        .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
        .map((k) => [k, sortKeys((v as Record<string, unknown>)[k])]),
    )
  }
  return v
}

/**
 * normalizeForDiff prepares an object's YAML for a cross-cluster diff (spec
 * §4.10): it drops status, server-managed metadata (managedFields,
 * resourceVersion, uid, creationTimestamp, generation, selfLink) and the
 * last-applied annotation, sorts map keys and re-emits YAML. Text that does
 * not parse as a YAML map is returned unchanged.
 */
export function normalizeForDiff(yaml: string): string {
  let obj: unknown
  try {
    // Integers too large for a number would compare as equal.
    obj = parse(yaml, { intAsBigInt: true })
  } catch {
    return yaml
  }
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return yaml
  const o = { ...(obj as Record<string, unknown>) }
  delete o.status
  const meta = o.metadata
  if (meta && typeof meta === 'object' && !Array.isArray(meta)) {
    const m = { ...(meta as Record<string, unknown>) }
    for (const k of VOLATILE_METADATA) delete m[k]
    const ann = m.annotations
    if (ann && typeof ann === 'object') {
      const a = { ...(ann as Record<string, unknown>) }
      delete a[LAST_APPLIED]
      if (Object.keys(a).length) m.annotations = a
      else delete m.annotations
    }
    o.metadata = m
  }
  return stringify(sortKeys(o), { lineWidth: 0 })
}
