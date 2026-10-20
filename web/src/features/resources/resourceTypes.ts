import type { GVR, ResourceType } from '@/transport/types'

/** Sidebar category order (spec §6; resources.Cat* order). */
export const CATEGORY_ORDER = [
  'Workloads',
  'Config',
  'Network',
  'Storage',
  'Access Control',
  'Cluster',
  'Custom Resources',
  'Other',
] as const

export interface CategoryGroup {
  category: string
  types: ResourceType[]
}

/**
 * groupByCategory groups resource types in the fixed category order; an
 * unknown category goes under Other. Within a group types sort by kind.
 */
export function groupByCategory(types: ResourceType[]): CategoryGroup[] {
  const known = new Set<string>(CATEGORY_ORDER)
  const by = new Map<string, ResourceType[]>()
  for (const t of types) {
    const cat = known.has(t.category) ? t.category : 'Other'
    const list = by.get(cat) ?? []
    list.push(t)
    by.set(cat, list)
  }
  return CATEGORY_ORDER.filter((c) => by.has(c)).map((c) => ({
    category: c,
    types: by.get(c)!.slice().sort((a, b) => a.kind.localeCompare(b.kind) || a.gvr.group.localeCompare(b.gvr.group)),
  }))
}

export function sameGVR(a: GVR | null | undefined, b: GVR | null | undefined): boolean {
  return !!a && !!b && a.group === b.group && a.version === b.version && a.resource === b.resource
}
