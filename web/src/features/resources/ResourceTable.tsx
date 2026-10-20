import {
  columnVisibilityFeature,
  createColumnHelper,
  rowSelectionFeature,
  rowSortingFeature,
  tableFeatures,
  useTable,
  type ColumnDef,
  type ColumnVisibilityState,
  type RowSelectionState,
  type SortingState,
  type Updater,
} from '@tanstack/react-table'
import { useVirtualizer } from '@tanstack/react-virtual'
import { ArrowDown, ArrowUp, Columns3, LoaderCircle, Trash2 } from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { formatAge, useNow } from '@/lib/age'
import { cn } from '@/lib/utils'
import { usePane, usePanes } from '@/state/panes'
import { AGE_COLUMN, cellValue, DEFAULT_SORT, sortKeys, type RowState, type Sort } from '@/state/rows'
import type { ObjectRef, Row } from '@/transport/types'

const features = tableFeatures({ rowSortingFeature, columnVisibilityFeature, rowSelectionFeature })
const helper = createColumnHelper<typeof features, Row>()

const SELECT_COLUMN = '__select'
const ROW_HEIGHT = 28

/** Status stripe colours (spec §6: colour-coded, readable in both themes). */
const STATUS_STRIPE: Record<string, string> = {
  ok: 'shadow-[inset_3px_0_0_var(--color-status-ok)]',
  warn: 'shadow-[inset_3px_0_0_var(--color-status-warn)]',
  error: 'shadow-[inset_3px_0_0_var(--color-status-error)]',
  pending: 'shadow-[inset_3px_0_0_var(--color-status-pending)]',
}

function AgeCell({ createdAt }: { createdAt: string }) {
  const now = useNow()
  return <>{formatAge(new Date(createdAt), new Date(now))}</>
}

function toSort(sorting: SortingState): Sort {
  const s = sorting[0]
  return s ? { column: s.id, desc: s.desc } : DEFAULT_SORT
}

interface ResourceTableProps {
  paneId: string
  state: RowState
  /** The subscription has not delivered its first snapshot yet. */
  loading?: boolean
  onSelect(ref: ObjectRef): void
  /** The cluster is read-only: bulk delete is disabled. */
  readOnly?: boolean
  /**
   * Bulk delete of the checked rows that still exist. Without it the table
   * has no bulk delete button.
   */
  onDeleteSelected?(refs: ObjectRef[]): void
}

/**
 * The live resource table of a pane: virtualised rows (TanStack Table +
 * Virtual), sortable headers, a column-visibility menu, a status stripe per
 * row, an Age column on one shared 1s clock, and a checkbox column for
 * multi-select with a bulk delete. Rows are keyed by row.key.
 */
export function ResourceTable({ paneId, state, loading = false, onSelect, readOnly = false, onDeleteSelected }: ResourceTableProps) {
  const pane = usePane(paneId)
  const update = usePanes((s) => s.update)
  const gvr = pane?.gvr ?? null
  // Sort and column visibility are controlled by the pane (persisted by the
  // workspace); row selection is local and resets with the table's key.
  const paneSort = pane?.sort ?? null
  const hidden = pane?.hiddenColumns
  const sorting = useMemo<SortingState>(() => (paneSort ? [{ id: paneSort.column, desc: paneSort.desc }] : []), [paneSort])
  const columnVisibility = useMemo<ColumnVisibilityState>(
    () => Object.fromEntries((hidden ?? []).map((c) => [c, false])),
    [hidden],
  )
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})

  // Rows removed on the server leave the selection, so a recreated object
  // with the same key is not silently re-selected.
  useEffect(() => {
    setRowSelection((sel) => {
      const keys = Object.keys(sel)
      const kept = keys.filter((k) => state.byKey.has(k))
      return kept.length === keys.length ? sel : Object.fromEntries(kept.map((k) => [k, sel[k]]))
    })
  }, [state.byKey])

  const setSorting = (u: Updater<SortingState>) => {
    const next = typeof u === 'function' ? u(sorting) : u
    update(paneId, { sort: next[0] ? { column: next[0].id, desc: next[0].desc } : null })
  }
  const setColumnVisibility = (u: Updater<ColumnVisibilityState>) => {
    const next = typeof u === 'function' ? u(columnVisibility) : u
    update(paneId, { hiddenColumns: Object.keys(next).filter((k) => next[k] === false) })
  }

  const data = useMemo(() => {
    const sort = toSort(sorting)
    // state.order is already sorted by DEFAULT_SORT.
    const keys = sort === DEFAULT_SORT ? state.order : sortKeys(state, sort)
    const rows: Row[] = []
    for (const k of keys) {
      const r = state.byKey.get(k)
      if (r) rows.push(r)
    }
    return rows
  }, [state, sorting])

  const columns = useMemo<ColumnDef<typeof features, Row, unknown>[]>(() => {
    const cols = state.columns
    const defs: ColumnDef<typeof features, Row, unknown>[] = [
      helper.display({
        id: SELECT_COLUMN,
        enableHiding: false,
        enableSorting: false,
        header: ({ table }) => (
          <input
            type="checkbox"
            aria-label="Select all"
            className="size-3.5 accent-primary"
            checked={table.getIsAllRowsSelected()}
            ref={(el) => {
              if (el) el.indeterminate = table.getIsSomeRowsSelected()
            }}
            onChange={table.getToggleAllRowsSelectedHandler()}
          />
        ),
        cell: ({ row }) => (
          <input
            type="checkbox"
            aria-label={`Select ${row.original.name}`}
            className="size-3.5 accent-primary"
            checked={row.getIsSelected()}
            onClick={(e) => e.stopPropagation()}
            onChange={row.getToggleSelectedHandler()}
          />
        ),
      }) as ColumnDef<typeof features, Row, unknown>,
    ]
    cols.forEach((c, i) => {
      defs.push(
        helper.accessor((r: Row) => cellValue(r, cols, i), {
          id: c.name,
          header: c.name,
          enableHiding: i !== 0,
        }) as ColumnDef<typeof features, Row, unknown>,
      )
    })
    if (cols.length > 0) {
      defs.push(
        helper.accessor((r: Row) => r.createdAt, {
          id: AGE_COLUMN,
          header: 'Age',
          cell: ({ row }) => <AgeCell createdAt={row.original.createdAt} />,
        }) as ColumnDef<typeof features, Row, unknown>,
      )
    }
    return defs
  }, [state.columns])

  const table = useTable({
    features,
    columns,
    data,
    getRowId: (r) => r.key,
    state: { sorting, columnVisibility, rowSelection },
    onSortingChange: setSorting,
    onColumnVisibilityChange: setColumnVisibility,
    onRowSelectionChange: setRowSelection,
    manualSorting: true,
    enableMultiSort: false,
    enableSortingRemoval: true,
  })

  const scrollRef = useRef<HTMLDivElement>(null)
  const rows = table.getRowModel().rows
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => ROW_HEIGHT,
    getItemKey: (i) => rows[i].id,
    overscan: 12,
  })

  const visibleLeaf = table.getVisibleLeafColumns()
  const template = visibleLeaf
    .map((c) => (c.id === SELECT_COLUMN ? '32px' : c.id === AGE_COLUMN ? '64px' : c.id === 'Name' ? 'minmax(200px,2fr)' : 'minmax(80px,1fr)'))
    .join(' ')

  const select = (r: Row) => {
    if (!gvr) return
    onSelect({ cluster: r.cluster, gvr, namespace: r.namespace, name: r.name })
  }

  const syncing = `Syncing ${gvr?.resource ?? 'resources'}…`
  // Only selected rows that still exist (a row may have been removed since).
  const selectedRows: Row[] = []
  for (const k of Object.keys(rowSelection)) {
    const r = rowSelection[k] ? state.byKey.get(k) : undefined
    if (r) selectedRows.push(r)
  }
  const selectedCount = selectedRows.length
  const deleteSelected = () => {
    if (!gvr || !onDeleteSelected || selectedRows.length === 0) return
    onDeleteSelected(selectedRows.map((r) => ({ cluster: r.cluster, gvr, namespace: r.namespace, name: r.name })))
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-2 border-b px-2 text-xs text-muted-foreground">
        {loading ? (
          <span role="status" className="flex items-center gap-1.5">
            <LoaderCircle className="size-3.5 animate-spin" aria-hidden />
            {syncing}
          </span>
        ) : (
          <span>
            {rows.length} {rows.length === 1 ? 'item' : 'items'}
            {selectedCount > 0 && ` · ${selectedCount} selected`}
          </span>
        )}
        {onDeleteSelected && selectedCount > 0 && (
          <GuardedButton
            variant="ghost"
            size="xs"
            className="text-status-error"
            readOnly={readOnly}
            onClick={deleteSelected}
          >
            <Trash2 aria-hidden />
            Delete selected ({selectedCount})
          </GuardedButton>
        )}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="sm" className="ml-auto h-6 gap-1 px-2 text-xs" aria-label="Columns">
              <Columns3 className="size-3.5" />
              Columns
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuLabel>Columns</DropdownMenuLabel>
            <DropdownMenuSeparator />
            {table
              .getAllLeafColumns()
              .filter((c) => c.getCanHide())
              .map((c) => (
                <DropdownMenuCheckboxItem
                  key={c.id}
                  checked={c.getIsVisible()}
                  onCheckedChange={(v) => c.toggleVisibility(Boolean(v))}
                  onSelect={(e) => e.preventDefault()}
                >
                  {c.id === AGE_COLUMN ? 'Age' : c.id}
                </DropdownMenuCheckboxItem>
              ))}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      <div ref={scrollRef} className="min-h-0 flex-1 overflow-auto" data-testid="resource-scroll">
        <table role="table" className="grid w-full text-xs" aria-rowcount={rows.length}>
          <thead className="sticky top-0 z-10 grid bg-background">
            {table.getHeaderGroups().map((g) => (
              <tr key={g.id} className="grid border-b" style={{ gridTemplateColumns: template }}>
                {g.headers.map((h) => {
                  const sorted = h.column.getIsSorted()
                  const canSort = h.column.getCanSort()
                  return (
                    <th
                      key={h.id}
                      className="flex items-center truncate px-2 py-1.5 text-left font-medium text-muted-foreground"
                      aria-sort={sorted === 'asc' ? 'ascending' : sorted === 'desc' ? 'descending' : undefined}
                    >
                      {h.isPlaceholder ? null : canSort ? (
                        <button
                          type="button"
                          className="flex min-w-0 items-center gap-1 hover:text-foreground"
                          onClick={h.column.getToggleSortingHandler()}
                        >
                          <span className="truncate">
                            <table.FlexRender header={h} />
                          </span>
                          {sorted === 'asc' && <ArrowUp className="size-3 shrink-0" aria-hidden />}
                          {sorted === 'desc' && <ArrowDown className="size-3 shrink-0" aria-hidden />}
                        </button>
                      ) : (
                        <table.FlexRender header={h} />
                      )}
                    </th>
                  )
                })}
              </tr>
            ))}
          </thead>
          <tbody className="relative grid" style={{ height: virtualizer.getTotalSize() }}>
            {virtualizer.getVirtualItems().map((item) => {
              const row = rows[item.index]
              return (
                <BodyRow
                  key={row.id}
                  row={row.original}
                  index={item.index}
                  start={item.start}
                  template={template}
                  selected={row.getIsSelected()}
                  onClick={select}
                >
                  {row.getVisibleCells().map((cell) => (
                    <td key={cell.id} className="flex items-center truncate px-2">
                      <span className="truncate">
                        <table.FlexRender cell={cell} />
                      </span>
                    </td>
                  ))}
                </BodyRow>
              )
            })}
          </tbody>
        </table>
        {loading && rows.length === 0 && (
          <div className="flex items-center justify-center gap-2 p-6 text-sm text-muted-foreground">
            <LoaderCircle className="size-4 animate-spin" aria-hidden />
            {syncing}
          </div>
        )}
      </div>
    </div>
  )
}

interface BodyRowProps {
  row: Row
  index: number
  start: number
  template: string
  selected: boolean
  onClick(r: Row): void
  children: ReactNode
}

function BodyRow({ row, index, start, template, selected, onClick, children }: BodyRowProps) {
  return (
    <tr
      data-testid="resource-row"
      data-index={index}
      data-status={row.status}
      aria-rowindex={index + 1}
      aria-selected={selected}
      onClick={(e: MouseEvent) => {
        if ((e.target as HTMLElement).closest('input')) return
        onClick(row)
      }}
      className={cn(
        'absolute grid w-full cursor-default border-b border-border/50 hover:bg-accent/50',
        STATUS_STRIPE[row.status],
        selected && 'bg-accent',
      )}
      style={{ gridTemplateColumns: template, height: ROW_HEIGHT, transform: `translateY(${start}px)` }}
    >
      {children}
    </tr>
  )
}
