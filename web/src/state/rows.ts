import { collator } from '@/lib/collate'
import type { ColumnHeader, Row, SparEvent } from '@/transport/types'

/** The live rows of one table subscription. */
export type RowState = { columns: ColumnHeader[]; byKey: Map<string, Row>; order: string[] }

/**
 * A sort key: a column name from `columns`, or AGE_COLUMN for the
 * client-side Age column. Comparators are ascending; `desc` reverses.
 */
export type Sort = { column: string; desc: boolean }

/** Column id of the client-side Age column (computed from row.createdAt). */
export const AGE_COLUMN = '__age'

export const DEFAULT_SORT: Sort = { column: 'Name', desc: false }

export const EMPTY_ROWS: RowState = { columns: [], byKey: new Map(), order: [] }


/** Fixed leading row fields that precede `cells` in the column list. */
function fixedCount(columns: ColumnHeader[]): number {
  if (columns.length === 0) return 0
  return columns.length > 1 && columns[1].name === 'Namespace' ? 2 : 1
}

/** cellValue returns the display text of column `i` for `row`. */
export function cellValue(row: Row, columns: ColumnHeader[], i: number): string {
  const fixed = fixedCount(columns)
  if (i === 0) return row.name
  if (i === 1 && fixed === 2) return row.namespace
  return row.cells?.[i - fixed] ?? ''
}

/** Leading integer of a GPUs cell (`"6/8"`, `"14/14 MIG"`, `"2"`); -1 when empty. */
function gpuAllocatable(v: string): number {
  const n = Number.parseInt(v, 10)
  return Number.isNaN(n) ? -1 : n
}

function numeric(v: string): number {
  if (v.trim() === '') return Number.NEGATIVE_INFINITY
  const n = Number(v)
  return Number.isNaN(n) ? Number.NEGATIVE_INFINITY : n
}

function time(v: string): number {
  const t = Date.parse(v)
  return Number.isNaN(t) ? Number.NEGATIVE_INFINITY : t
}

function cmpNum(a: number, b: number): number {
  return a === b ? 0 : a < b ? -1 : 1
}

type Cmp = (a: Row, b: Row) => number

/**
 * Client-side columns (CPU, Memory, ⚠…) sort by a numeric key per row;
 * NaN sorts first, like an empty cell.
 */
export type ExtraSortKeys = Record<string, (r: Row) => number>

function finite(n: number): number {
  return Number.isNaN(n) ? Number.NEGATIVE_INFINITY : n
}

/** comparator builds an ascending-or-descending row comparator for a sort key. */
export function comparator(columns: ColumnHeader[], sort: Sort, extra?: ExtraSortKeys): Cmp {
  let base: Cmp
  const key = extra?.[sort.column]
  if (key) {
    base = (a, b) => cmpNum(finite(key(a)), finite(key(b)))
  } else if (sort.column === AGE_COLUMN) {
    // Youngest first: ascending age is descending creation time.
    base = (a, b) => cmpNum(time(b.createdAt), time(a.createdAt))
  } else {
    const i = columns.findIndex((c) => c.name === sort.column)
    if (i < 0) {
      base = () => 0
    } else {
      const col = columns[i]
      const v = (r: Row) => cellValue(r, columns, i)
      if (col.name === 'GPUs') base = (a, b) => cmpNum(gpuAllocatable(v(a)), gpuAllocatable(v(b)))
      // By family, then by the column text (product): spec §6.1.
      else if (col.name === 'Accelerator')
        base = (a, b) => collator.compare(a.accelerator?.family ?? '', b.accelerator?.family ?? '') || collator.compare(v(a), v(b))
      else if (col.type === 'integer' || col.type === 'number') base = (a, b) => cmpNum(numeric(v(a)), numeric(v(b)))
      else if (col.type === 'date') base = (a, b) => cmpNum(time(v(a)), time(v(b)))
      else base = (a, b) => collator.compare(v(a), v(b))
    }
  }
  const dir = sort.desc ? -1 : 1
  // Stable tie-break on namespace, name, key so live updates do not shuffle.
  return (a, b) =>
    dir * base(a, b) ||
    collator.compare(a.namespace, b.namespace) ||
    collator.compare(a.name, b.name) ||
    (a.key < b.key ? -1 : a.key > b.key ? 1 : 0)
}

/** sortKeys returns the row keys of `s` ordered by `sort`. */
export function sortKeys(s: RowState, sort: Sort, extra?: ExtraSortKeys): string[] {
  const cmp = comparator(s.columns, sort, extra)
  const rows = [...s.byKey.values()].sort(cmp)
  return rows.map((r) => r.key)
}

function replace(columns: ColumnHeader[] | undefined, rows: Row[] | undefined, sort: Sort): RowState {
  const byKey = new Map<string, Row>()
  for (const r of rows ?? []) byKey.set(r.key, r)
  const next: RowState = { columns: columns ?? [], byKey, order: [] }
  next.order = sortKeys(next, sort)
  return next
}

/**
 * applyEvent folds one stream event into the row state. It is pure:
 * snapshot/resync replace the state (missing columns/rows mean empty), delta
 * upserts added/updated and deletes removed. `order` is kept sorted by
 * `sort`. Events that carry no rows return `s` unchanged.
 */
export function applyEvent(s: RowState, e: SparEvent, sort: Sort = DEFAULT_SORT): RowState {
  switch (e.type) {
    case 'snapshot':
    case 'resync':
      return replace(e.columns, e.rows, sort)
    case 'delta': {
      const byKey = new Map(s.byKey)
      for (const r of e.added ?? []) byKey.set(r.key, r)
      for (const r of e.updated ?? []) byKey.set(r.key, r)
      for (const k of e.removed ?? []) byKey.delete(k)
      const next: RowState = { columns: s.columns, byKey, order: [] }
      next.order = sortKeys(next, sort)
      return next
    }
    default:
      return s
  }
}
