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
import { AcceleratorIcon } from '@/features/gpu/AcceleratorIcon'
import { filterByGpu } from '@/features/gpu/gpuFilter'
import { GpuFilterChips } from '@/features/gpu/GpuFilterChips'
import { Splitter } from '@/features/layout/Splitter'
import { formatAge, useNow } from '@/lib/age'
import { formatBytes, parseQuantity } from '@/lib/quantity'
import { shortName } from '@/features/clusters/health'
import { cn } from '@/lib/utils'
import { COLUMN_MAX_WIDTH, COLUMN_MIN_WIDTH, columnWidthKey, usePane, usePanes } from '@/state/panes'
import { useVisibleRows } from '@/state/visibleRows'
import {
  AGE_COLUMN,
  cellValue,
  DEFAULT_SORT,
  sortKeys,
  type ExtraSortKeys,
  type RowState,
  type Sort,
} from '@/state/rows'
import type { ObjectRef, ResourceType, Row, VolumeUsage } from '@/transport/types'
import { ContainerDots, containerSeverity } from './cells/ContainerDots'
import { LinkCell } from './cells/LinkCell'
import { rowWarning, WarningCell } from './cells/WarningCell'
import { kindTarget, openNamespace, openObject } from './links'
import { isPodsGVR, type PodMetrics } from './usePodMetrics'

const features = tableFeatures({ rowSortingFeature, columnVisibilityFeature, rowSelectionFeature })
const helper = createColumnHelper<typeof features, Row>()

const SELECT_COLUMN = '__select'
const CLUSTER_COLUMN = 'Cluster'
const WARNING_COLUMN = '__warning'
const CPU_COLUMN = 'CPU'
/** PVC table: live usage of mounted claims (kubelet stats). */
const USED_COLUMN = 'Used'
const MEMORY_COLUMN = 'Memory'
const CONTAINERS_COLUMN = 'Containers'
const ROW_HEIGHT = 28

/**
 * Pod table column order (spec §6.5): ☐, Name, ⚠, Namespace, CPU, Memory,
 * Containers, Restarts, Controlled By, Node, QoS, Age, Status. GPUs (spec
 * §4.9) sits with the usage columns; Ready duplicates the circles and is
 * hidden by default. Columns not listed keep their order at the end.
 */
const POD_ORDER = [
  SELECT_COLUMN,
  'Name',
  WARNING_COLUMN,
  'Namespace',
  CPU_COLUMN,
  MEMORY_COLUMN,
  'GPUs',
  CONTAINERS_COLUMN,
  'Restarts',
  'Controlled By',
  'Node',
  'QoS',
  AGE_COLUMN,
  'Status',
]
const POD_DEFAULT_HIDDEN = ['Ready']
const NO_HIDDEN: string[] = []

/** Menu labels of columns whose id is not their name. */
const COLUMN_LABEL: Record<string, string> = { [AGE_COLUMN]: 'Age', [WARNING_COLUMN]: 'Warning' }

const FIXED_WIDTH: Record<string, string> = {
  [SELECT_COLUMN]: '32px',
  [WARNING_COLUMN]: '28px',
  [AGE_COLUMN]: '64px',
  [CPU_COLUMN]: '72px',
  [MEMORY_COLUMN]: '80px',
}

function isNodesGVR(gvr: { group: string; resource: string } | null): boolean {
  return !!gvr && gvr.group === '' && gvr.resource === 'nodes'
}

function usedFraction(v: VolumeUsage | undefined): number {
  return v && v.capacityBytes > 0 ? v.usedBytes / v.capacityBytes : -1
}

/** VolumeUsedCell: used bytes and percent of the volume, amber past 80%, red past 90%. */
function VolumeUsedCell({ usage }: { usage: VolumeUsage | undefined }) {
  if (!usage) return <span className="text-muted-foreground" title="Not mounted, or usage not reported">—</span>
  const f = usedFraction(usage)
  const pct = Math.round(Math.max(0, f) * 100)
  return (
    <span
      className={cn('tabular-nums', f >= 0.9 ? 'text-usage-high' : f >= 0.8 ? 'text-usage-warn' : undefined)}
      title={`${formatBytes(usage.usedBytes)} of ${formatBytes(usage.capacityBytes)} used, ${formatBytes(usage.availableBytes)} free`}
    >
      {formatBytes(usage.usedBytes)} ({pct}%)
    </span>
  )
}

function metricsKey(r: Row): string {
  return `${r.namespace}/${r.name}`
}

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
  /**
   * The cluster's resource types, to resolve Controlled By links; null or
   * undefined while unknown (well-known kinds still link).
   */
  types?: ResourceType[] | null
  /** Pod usage from metrics-server (Pods table only). */
  metrics?: PodMetrics
  /** Mounted claims' usage keyed "namespace/name" (PVC table only). */
  volumes?: Record<string, VolumeUsage> | null
}

/**
 * The live resource table of a pane: virtualised rows (TanStack Table +
 * Virtual), sortable headers, a column-visibility menu, a status stripe per
 * row, an Age column on one shared 1s clock, and a checkbox column for
 * multi-select with a bulk delete. Rows are keyed by row.key.
 */
export function ResourceTable({
  paneId,
  state,
  loading = false,
  onSelect,
  readOnly = false,
  onDeleteSelected,
  types,
  metrics,
  volumes,
}: ResourceTableProps) {
  const pane = usePane(paneId)
  const update = usePanes((s) => s.update)
  const gvr = pane?.gvr ?? null
  const widths = usePanes((s) => (gvr ? s.columnWidths[columnWidthKey(gvr)] : undefined))
  const setColumnWidth = usePanes((s) => s.setColumnWidth)
  const pods = isPodsGVR(gvr)
  const pvcs = !!gvr && gvr.group === '' && gvr.resource === 'persistentvolumeclaims'
  const nodes = isNodesGVR(gvr)
  const merged = (pane?.compareClusters?.length ?? 0) > 1
  const gpuFilter = nodes ? pane?.gpuFilter : undefined
  const usage = metrics?.usage ?? null
  // Sort and column visibility are controlled by the pane (persisted by the
  // workspace); row selection is local and resets with the table's key.
  const paneSort = pane?.sort ?? null
  const hidden = pane?.hiddenColumns
  const shown = pane?.shownColumns
  // Columns hidden for this type unless the user turned them on.
  const defaultHidden = pods ? POD_DEFAULT_HIDDEN : NO_HIDDEN
  const sorting = useMemo<SortingState>(() => (paneSort ? [{ id: paneSort.column, desc: paneSort.desc }] : []), [paneSort])
  const columnVisibility = useMemo<ColumnVisibilityState>(() => {
    const v: ColumnVisibilityState = {}
    for (const c of defaultHidden) if (!(shown ?? []).includes(c)) v[c] = false
    for (const c of hidden ?? []) v[c] = false
    return v
  }, [hidden, shown, defaultHidden])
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
    update(paneId, {
      hiddenColumns: Object.keys(next).filter((k) => next[k] === false && !defaultHidden.includes(k)),
      shownColumns: defaultHidden.filter((k) => next[k] === true),
    })
  }

  // Client-side columns sort numerically (quantities parsed, not compared as text).
  const extraSort = useMemo<ExtraSortKeys>(
    () => ({
      [CPU_COLUMN]: (r) => parseQuantity(usage?.[metricsKey(r)]?.cpu ?? ''),
      [MEMORY_COLUMN]: (r) => parseQuantity(usage?.[metricsKey(r)]?.memory ?? ''),
      // Judged at sort time; the cells tick on the shared clock.
      [WARNING_COLUMN]: (r) => (rowWarning(r, Date.now()) ? 1 : 0),
      // Worst state first when descending, then by count.
      [CONTAINERS_COLUMN]: (r) => containerSeverity(r.containers) * 10_000 + (r.containers?.length ?? 0),
      // Fullest first when descending; unmounted claims sort as empty.
      [USED_COLUMN]: (r) => usedFraction(volumes?.[`${r.namespace}/${r.name}`]),
    }),
    [usage, volumes],
  )

  const data = useMemo(() => {
    const sort = toSort(sorting)
    // state.order is already sorted by DEFAULT_SORT.
    const keys = sort === DEFAULT_SORT ? state.order : sortKeys(state, sort, pods || pvcs ? extraSort : undefined)
    const rows: Row[] = []
    for (const k of keys) {
      const r = state.byKey.get(k)
      if (r) rows.push(r)
    }
    return filterByGpu(rows, gpuFilter)
  }, [state, sorting, pods, extraSort, gpuFilter])
  // Every node row, unfiltered, for the chip counts.
  const allRows = useMemo(() => (nodes ? [...state.byKey.values()] : []), [nodes, state.byKey])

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
    const link = (name: string, i: number): ColumnDef<typeof features, Row, unknown>['cell'] | undefined => {
      // Node rows: the accelerator icon before the name (spec §6.1).
      if (nodes && i === 0)
        return ({ row }) => {
          const r = row.original
          return (
            <span className="flex min-w-0 items-center gap-1.5">
              {r.accelerator && <AcceleratorIcon accelerator={r.accelerator} size={14} />}
              <span className="truncate">{r.name}</span>
            </span>
          )
        }
      if (!pods) return undefined
      if (name === 'Namespace')
        return ({ row }) => (
          <LinkCell text={row.original.namespace} onOpen={() => openNamespace(paneId, row.original.namespace)} />
        )
      if (name === 'Node') {
        const node = kindTarget(types, 'v1', 'Node')
        return ({ row }) => {
          const r = row.original
          const text = cellValue(r, cols, i)
          return <LinkCell text={text} onOpen={node ? () => openObject(paneId, r.cluster, node, '', text) : undefined} />
        }
      }
      if (name === 'Controlled By')
        return ({ row }) => {
          const r = row.original
          const o = r.owner
          const target = o ? kindTarget(types, o.apiVersion, o.kind) : null
          return (
            <LinkCell
              text={cellValue(r, cols, i)}
              onOpen={o && target ? () => openObject(paneId, r.cluster, target, r.namespace, o.name) : undefined}
            />
          )
        }
      return undefined
    }
    cols.forEach((c, i) => {
      const cell = link(c.name, i)
      defs.push(
        helper.accessor((r: Row) => cellValue(r, cols, i), {
          id: c.name,
          header: c.name,
          enableHiding: i !== 0,
          ...(cell ? { cell } : {}),
        }) as ColumnDef<typeof features, Row, unknown>,
      )
    })
    // Merged compare: which cluster each row comes from, right after Name.
    if (merged && cols.length > 0) {
      defs.splice(
        2,
        0,
        helper.accessor((r: Row) => r.cluster, {
          id: CLUSTER_COLUMN,
          header: 'Cluster',
          enableSorting: false,
          cell: ({ row }) => <span title={row.original.cluster}>{shortName(row.original.cluster)}</span>,
        }) as ColumnDef<typeof features, Row, unknown>,
      )
    }
    if (cols.length > 0) {
      defs.push(
        helper.accessor((r: Row) => r.createdAt, {
          id: AGE_COLUMN,
          header: 'Age',
          cell: ({ row }) => <AgeCell createdAt={row.original.createdAt} />,
        }) as ColumnDef<typeof features, Row, unknown>,
      )
    }
    if (pvcs && cols.length > 0) {
      defs.push(
        helper.accessor((r: Row) => String(volumes?.[`${r.namespace}/${r.name}`]?.usedBytes ?? ''), {
          id: USED_COLUMN,
          header: USED_COLUMN,
          cell: ({ row }) => <VolumeUsedCell usage={volumes?.[`${row.original.namespace}/${row.original.name}`]} />,
        }) as ColumnDef<typeof features, Row, unknown>,
      )
    }
    if (pods && cols.length > 0) {
      defs.push(
        helper.accessor((r: Row) => r.warning ?? '', {
          id: WARNING_COLUMN,
          header: () => <span aria-label="Warning">⚠</span>,
          cell: ({ row }) => <WarningCell row={row.original} />,
        }) as ColumnDef<typeof features, Row, unknown>,
        helper.accessor((r: Row) => usage?.[metricsKey(r)]?.cpu ?? '', {
          id: CPU_COLUMN,
          header: CPU_COLUMN,
        }) as ColumnDef<typeof features, Row, unknown>,
        helper.accessor((r: Row) => usage?.[metricsKey(r)]?.memory ?? '', {
          id: MEMORY_COLUMN,
          header: MEMORY_COLUMN,
        }) as ColumnDef<typeof features, Row, unknown>,
        helper.accessor((r: Row) => String(r.containers?.length ?? 0), {
          id: CONTAINERS_COLUMN,
          header: CONTAINERS_COLUMN,
          cell: ({ row }) => <ContainerDots containers={row.original.containers} />,
        }) as ColumnDef<typeof features, Row, unknown>,
      )
      const rank = (id: string) => {
        const k = POD_ORDER.indexOf(id)
        return k < 0 ? POD_ORDER.length : k
      }
      // Stable: unlisted columns keep their relative order at the end.
      return defs
        .map((d, k) => ({ d, k }))
        .sort((a, b) => rank(a.d.id ?? '') - rank(b.d.id ?? '') || a.k - b.k)
        .map((x) => x.d)
    }
    return defs
  }, [state.columns, pods, nodes, paneId, types, usage, merged])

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
    .map((c) =>
      widths?.[c.id] !== undefined
        ? `${widths[c.id]}px`
        : (FIXED_WIDTH[c.id] ?? (c.id === 'Name' ? 'minmax(200px,2fr)' : 'minmax(80px,1fr)')),
    )
    .join(' ')

  // Publish the display order for j/k and the palette's object jump.
  useEffect(() => {
    useVisibleRows.getState().set(paneId, data)
  }, [paneId, data])

  // Keep the selected row in view when it moves (j/k, palette jump).
  const selection = pane?.selection
  const selectedIndex = selection
    ? rows.findIndex(
        (r) => r.original.cluster === selection.cluster && r.original.namespace === selection.namespace && r.original.name === selection.name,
      )
    : -1
  useEffect(() => {
    if (selectedIndex >= 0) virtualizer.scrollToIndex(selectedIndex, { align: 'auto' })
  }, [selectedIndex, virtualizer])

  const headerEls = useRef(new Map<string, HTMLElement>())
  // Double-click on a column edge: fit the widest rendered cell or header.
  const autoFit = (id: string) => {
    if (!gvr) return
    let widest = 0
    for (const el of scrollRef.current?.querySelectorAll<HTMLElement>('[data-column]') ?? []) {
      if (el.dataset.column === id) widest = Math.max(widest, el.firstElementChild?.scrollWidth ?? 0)
    }
    // px-2 padding on both sides.
    if (widest > 0) setColumnWidth(gvr, id, widest + 16)
  }

  const select = (r: Row) => {
    if (!gvr) return
    onSelect({ cluster: r.cluster, gvr, namespace: r.namespace, name: r.name })
  }

  const syncing = `Syncing ${gvr?.resource ?? 'resources'}…`
  // Only selected rows that still exist (a row may have been removed since)
  // and that the GPU filter shows.
  const visibleKeys = gpuFilter ? new Set(data.map((r) => r.key)) : null
  const selectedRows: Row[] = []
  for (const k of Object.keys(rowSelection)) {
    const r = rowSelection[k] && (!visibleKeys || visibleKeys.has(k)) ? state.byKey.get(k) : undefined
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
        {pods && metrics?.error && (
          <span data-testid="metrics-notice" className="truncate text-status-warn" title={metrics.error.message}>
            {metrics.error.code === 'not_found'
              ? 'metrics-server is not installed: CPU and Memory are empty'
              : metrics.error.code === 'forbidden'
                ? 'No permission to read pod metrics'
                : `CPU and Memory unavailable: ${metrics.error.message}`}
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
                  {COLUMN_LABEL[c.id] ?? c.id}
                </DropdownMenuCheckboxItem>
              ))}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      {nodes && <GpuFilterChips rows={allRows} value={gpuFilter} onChange={(f) => update(paneId, { gpuFilter: f })} />}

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
                      data-column={h.column.id}
                      ref={(el) => {
                        if (el) headerEls.current.set(h.column.id, el)
                        else headerEls.current.delete(h.column.id)
                      }}
                      className="relative flex items-center truncate px-2 py-1.5 text-left font-medium text-muted-foreground"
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
                      {gvr && h.column.id !== SELECT_COLUMN && (
                        <Splitter
                          label={`Resize column ${COLUMN_LABEL[h.column.id] ?? h.column.id}`}
                          orientation="vertical"
                          min={COLUMN_MIN_WIDTH}
                          max={COLUMN_MAX_WIDTH}
                          value={widths?.[h.column.id]}
                          measure={() => headerEls.current.get(h.column.id)?.offsetWidth ?? COLUMN_MIN_WIDTH}
                          onChange={(px) => setColumnWidth(gvr, h.column.id, px)}
                          onDoubleClick={() => autoFit(h.column.id)}
                          className="absolute inset-y-0 right-0"
                        />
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
                  current={item.index === selectedIndex}
                  onClick={select}
                >
                  {row.getVisibleCells().map((cell) => (
                    <td key={cell.id} data-column={cell.column.id} className="flex items-center truncate px-2">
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
  /** The row shown in the detail panel. */
  current: boolean
  onClick(r: Row): void
  children: ReactNode
}

function BodyRow({ row, index, start, template, selected, current, onClick, children }: BodyRowProps) {
  return (
    <tr
      data-testid="resource-row"
      data-index={index}
      data-status={row.status}
      aria-rowindex={index + 1}
      aria-selected={selected}
      aria-current={current || undefined}
      onClick={(e: MouseEvent) => {
        if ((e.target as HTMLElement).closest('input')) return
        onClick(row)
      }}
      className={cn(
        'absolute grid w-full cursor-default border-b border-border/50 hover:bg-accent/50',
        STATUS_STRIPE[row.status],
        selected && 'bg-accent',
        current && 'bg-primary/10 outline outline-1 -outline-offset-1 outline-primary/40',
      )}
      style={{ gridTemplateColumns: template, height: ROW_HEIGHT, transform: `translateY(${start}px)` }}
    >
      {children}
    </tr>
  )
}
