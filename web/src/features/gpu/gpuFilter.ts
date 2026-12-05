import type { Row } from '@/transport/types'

/**
 * A node table GPU filter (spec §6.1), kept in the pane as `gpuFilter`:
 * `''` (or absent) is all nodes, `'gpu'` nodes with an accelerator, and
 * `'family:<family>'` nodes of one accelerator family.
 */
export type GpuFilter = string

export const FAMILY = 'family:'

/** filterByGpu keeps the rows a GPU filter selects (client-side, on row.accelerator). */
export function filterByGpu<R extends Pick<Row, 'accelerator'>>(rows: R[], filter: GpuFilter | undefined): R[] {
  if (!filter) return rows
  if (filter === 'gpu') return rows.filter((r) => r.accelerator)
  if (filter.startsWith(FAMILY)) {
    const family = filter.slice(FAMILY.length)
    return rows.filter((r) => r.accelerator?.family === family)
  }
  return rows
}

