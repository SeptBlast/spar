import { ChevronRight, RefreshCw } from 'lucide-react'
import { useCallback, useEffect, useId, useMemo, type ReactNode } from 'react'
import { create } from 'zustand'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { ResourcesCard, UsageBar } from '@/features/details/ResourcesCard'
import { AcceleratorIcon } from '@/features/gpu/AcceleratorIcon'
import { shortProduct } from '@/features/gpu/familyTokens'
import { usePolledCall } from '@/features/resources/usePolledCall'
import { usePaneCluster, useSubscription } from '@/features/resources/useSubscription'
import { StorageSection } from '@/features/storage/StorageSection'
import { useStorageSummary } from '@/features/storage/useStorageSummary'
import { formatQuantity } from '@/lib/quantity'
import { cn } from '@/lib/utils'
import { cellValue, type RowState } from '@/state/rows'
import type { ClusterSummary, GPUInventoryRow, Query, ResourceLine } from '@/transport/types'
import { useSummaryCache } from './summaryCache'

const NODES_GVR = { group: '', version: 'v1', resource: 'nodes' } as const

/** How often the Overview refreshes ClusterSummary while visible (spec §6.1). */
export const OVERVIEW_POLL_MS = 30_000

/** NotReady and cordoned node counts from the live nodes subscription's Status column. */
function nodeHealth(state: RowState): { notReady: number; cordoned: number } {
  const i = state.columns.findIndex((c) => c.name === 'Status')
  let notReady = 0
  let cordoned = 0
  if (i < 0) return { notReady, cordoned }
  for (const r of state.byKey.values()) {
    const parts = cellValue(r, state.columns, i).split(',')
    if (!parts.includes('Ready')) notReady++
    if (parts.includes('SchedulingDisabled')) cordoned++
  }
  return { notReady, cordoned }
}

function Pill({ testId, count, label, title }: { testId: string; count: number; label: string; title: string }) {
  return (
    <span
      data-testid={testId}
      title={title}
      className={cn(
        'inline-flex items-center rounded-full border px-2 py-0.5 text-xs tabular-nums',
        count > 0 ? 'border-status-warn/60 font-medium text-usage-warn' : 'text-muted-foreground',
      )}
    >
      {count} {label}
    </span>
  )
}

function Tile({ name, value, children }: { name: string; value: ReactNode; children?: ReactNode }) {
  return (
    <div role="group" aria-label={name} className="grid min-w-40 gap-1 rounded-md border bg-card p-3">
      <span className="text-xs text-muted-foreground">{name}</span>
      <span data-testid="tile-value" className="text-lg font-semibold tabular-nums">
        {value}
      </span>
      {children}
    </div>
  )
}

function ResourceTile({ name, line }: { name: string; line: ResourceLine | undefined }) {
  if (!line) return <Tile name={name} value="—" />
  const fmt = (q: string) => formatQuantity(line.name, q)
  return (
    <Tile name={name} value={fmt(line.allocatable)}>
      <span className="text-xs text-muted-foreground">
        {fmt(line.requested)} requested of {fmt(line.allocatable)} allocatable
      </span>
      <UsageBar fraction={line.requestedFraction} label={name} />
    </Tile>
  )
}

function GpuTile({ rows }: { rows: GPUInventoryRow[] }) {
  const sum = (pick: (r: GPUInventoryRow) => number, unit: string) =>
    rows.filter((r) => r.unit === unit).reduce((n, r) => n + pick(r), 0)
  const gpus = rows.reduce((n, r) => n + r.gpus, 0)
  const alloc = sum((r) => r.allocatable, 'gpu')
  const req = sum((r) => r.requested, 'gpu')
  const free = sum((r) => r.free, 'gpu')
  const slices = sum((r) => r.allocatable, 'mig-slice')
  return (
    <Tile name="GPUs" value={gpus}>
      <span className="text-xs text-muted-foreground">
        {req} requested of {alloc} allocatable · {free} free
      </span>
      {alloc > 0 && <UsageBar fraction={req / alloc} label="GPUs" />}
      {slices > 0 && (
        <span className="text-xs text-muted-foreground">
          {sum((r) => r.requested, 'mig-slice')} of {slices} MIG slices requested
        </span>
      )}
    </Tile>
  )
}

/** Inventory headers; MIG tables name their unit so position or colour is never the only cue. */
function inventoryHeaders(mig: boolean): string[] {
  const u = (h: string) => (mig ? `${h} (slices)` : h)
  return ['Family', 'Product', 'Unit', 'Nodes', 'GPUs', u('Allocatable'), u('Requested'), u('Free'), 'NotReady', 'Cordoned']
}

function Inventory({ rows, mig }: { rows: GPUInventoryRow[]; mig: boolean }) {
  return (
    <table aria-label={mig ? 'MIG inventory' : 'GPU inventory'} className="w-full text-xs">
      <thead>
        <tr className="border-b text-left text-muted-foreground">
          {inventoryHeaders(mig).map((h, i) => (
            <th key={h} className={cn('py-1 pr-3 font-medium', i > 2 && 'text-right')}>
              {h}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => (
          <tr key={`${r.vendor}|${r.family}|${r.product}|${r.mig}`} data-testid="inventory-row" className="border-b border-border/50">
            <td className="py-1 pr-3">
              <span className="flex items-center gap-1.5">
                <AcceleratorIcon accelerator={r} size={14} />
                <span>{r.family}</span>
              </span>
            </td>
            <td className="py-1 pr-3" title={r.product}>
              {shortProduct(r.product) || '—'}
            </td>
            <td className="py-1 pr-3">{r.unit === 'mig-slice' ? 'MIG slices' : 'GPUs'}</td>
            {[r.nodes, r.gpus, r.allocatable, r.requested, r.free].map((v, i) => (
              <td key={i} className="py-1 pr-3 text-right tabular-nums">
                {v}
              </td>
            ))}
            {[r.notReady, r.cordoned].map((v, i) => (
              <td key={`w${i}`} className={cn('py-1 pr-3 text-right tabular-nums', v > 0 && 'font-medium text-usage-warn')}>
                {v}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

/** Collapsed Overview sections, by title; shared by every cluster and kept for the session. */
const useCollapsed = create<{ closed: Record<string, boolean>; toggle(title: string): void }>()((set) => ({
  closed: {},
  toggle: (title) => set((s) => ({ closed: { ...s.closed, [title]: !s.closed[title] } })),
}))

/** OverviewSection is a titled section whose heading expands or collapses it. */
function OverviewSection({ title, extra, children }: { title: string; extra?: ReactNode; children: ReactNode }) {
  const open = useCollapsed((s) => !s.closed[title])
  const toggle = useCollapsed((s) => s.toggle)
  const id = useId()
  return (
    <section aria-label={title} className="grid gap-2">
      <h3 className="flex items-center gap-2">
        <button
          type="button"
          aria-expanded={open}
          aria-controls={open ? id : undefined}
          onClick={() => toggle(title)}
          className="flex items-center gap-1 rounded text-xs font-semibold tracking-wide text-muted-foreground uppercase hover:text-foreground"
        >
          <ChevronRight aria-hidden className={cn('size-3.5 transition-transform', open && 'rotate-90')} />
          {title}
        </button>
        {extra}
      </h3>
      {open && (
        <div id={id} className="grid gap-2">
          {children}
        </div>
      )}
    </section>
  )
}

/**
 * ClusterOverview is the cluster's Overview entry (spec §6.1, §6.4): node
 * count with NotReady and cordoned pills, totals tiles for CPU, Memory,
 * Ephemeral storage and GPUs, the full totals table and the GPU inventory
 * by family and product. ClusterSummary is called only for a usable cluster
 * (never connecting), on demand and every 30s while the window is visible,
 * one call at a time. The last summary is cached for the cluster tree
 * tooltip.
 */
export function ClusterOverview({ paneId }: { paneId: string }) {
  const transport = useTransport()
  const cluster = usePaneCluster(paneId)
  const usable = useClusterUsable(cluster)
  const q = useMemo<Query | null>(
    () =>
      cluster ? { clusters: [cluster], gvr: { ...NODES_GVR }, namespaces: [], labelSelector: '', search: '' } : null,
    [cluster],
  )
  const { state, error: nodesError, loading } = useSubscription(q)
  const fetchSummary = useCallback((id: string) => transport.call('ClusterSummary', id), [transport])
  const summary = usePolledCall<ClusterSummary>(usable && cluster ? cluster : null, fetchSummary, OVERVIEW_POLL_MS)
  const storageOpen = useCollapsed((s) => !s.closed.Storage)
  const storage = useStorageSummary(cluster, storageOpen)
  const cache = useSummaryCache((s) => s.set)
  useEffect(() => {
    if (cluster && summary.data) cache(cluster, summary.data)
  }, [cluster, summary.data, cache])

  const health = nodeHealth(state)
  const gpuRows = summary.data?.gpus ?? []
  const totals = summary.data?.totals ?? []
  const total = (name: string) => totals.find((l) => l.name === name)
  const wholeRows = gpuRows.filter((r) => r.unit !== 'mig-slice')
  const migRows = gpuRows.filter((r) => r.unit === 'mig-slice')
  const gpuNotReady = gpuRows.reduce((n, r) => n + r.notReady, 0)
  const gpuCordoned = gpuRows.reduce((n, r) => n + r.cordoned, 0)
  // The live node list is newer than the last summary: once it has loaded,
  // it alone decides; until then the summary's GPU-node counts stand in.
  const live = !loading && !nodesError
  const notReady = live ? health.notReady : gpuNotReady
  const cordoned = live ? health.cordoned : gpuCordoned

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-4">
      <div className="flex flex-wrap items-center gap-3">
        <h2 className="text-base font-semibold">Overview</h2>
        <span className="text-sm text-muted-foreground">
          Nodes{' '}
          <span data-testid="overview-node-count" className="text-foreground tabular-nums">
            {nodesError ? <span className="text-status-error">{nodesError.message}</span> : loading ? '…' : state.byKey.size}
          </span>
        </span>
        <Pill
          testId="pill-notready"
          count={notReady}
          label="NotReady"
          title={`Nodes that are not Ready (${gpuNotReady} with accelerators)`}
        />
        <Pill
          testId="pill-cordoned"
          count={cordoned}
          label="Cordoned"
          title={`Cordoned nodes (${gpuCordoned} with accelerators)`}
        />
        <Button
          variant="ghost"
          size="sm"
          className="ml-auto h-7 gap-1 text-xs"
          aria-label="Refresh"
          disabled={!usable || summary.busy}
          onClick={summary.refresh}
        >
          <RefreshCw aria-hidden className={cn('size-3.5', summary.busy && 'animate-spin')} />
          Refresh
        </Button>
      </div>

      {summary.error && (
        <p role="alert" className="text-xs text-status-error">
          Could not load the cluster summary: {summary.error.message}
        </p>
      )}

      {!summary.data ? (
        !summary.error && <p className="text-xs text-muted-foreground">Loading resource totals…</p>
      ) : (
        <>
          <div className="flex flex-wrap gap-3">
            <ResourceTile name="CPU" line={total('cpu')} />
            <ResourceTile name="Memory" line={total('memory')} />
            <ResourceTile name="Ephemeral storage" line={total('ephemeral-storage')} />
            <GpuTile rows={gpuRows} />
          </div>

          <OverviewSection title="GPU inventory">
            {gpuRows.length === 0 ? (
              <p className="text-xs text-muted-foreground">No accelerator nodes in this cluster.</p>
            ) : (
              <>
                {wholeRows.length > 0 && <Inventory rows={wholeRows} mig={false} />}
                {migRows.length > 0 && <Inventory rows={migRows} mig />}
              </>
            )}
          </OverviewSection>

          <OverviewSection
            title="Storage"
            extra={
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label="Refresh storage"
                title="Refresh storage"
                disabled={!usable || storage.busy}
                onClick={storage.refresh}
              >
                <RefreshCw aria-hidden className={cn(storage.busy && 'animate-spin')} />
              </Button>
            }
          >
            <StorageSection summary={storage} />
          </OverviewSection>

          <OverviewSection title="Totals">
            <ResourcesCard summary={{ lines: totals }} />
          </OverviewSection>
        </>
      )}
    </div>
  )
}
