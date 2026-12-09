import { ChevronLeft, ChevronRight, Merge, Unplug, X } from 'lucide-react'
import { Fragment, useEffect, useRef, useState, type ComponentProps, type ReactNode } from 'react'
import { useStore } from 'zustand'
import { useClusterStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { ConfirmDeleteDialog } from '@/features/actions/ConfirmDeleteDialog'
import { ClusterPicker } from '@/features/catalog/ClusterPicker'
import { HEALTH_DOT_CLASS, shortName, STATE_LABEL } from '@/features/clusters/health'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { useDiscovery } from '@/features/nav/discovery'
import { Splitter } from '@/features/layout/Splitter'
import { ApplicationsView } from '@/features/nav/ApplicationsView'
import { ClusterOverview } from '@/features/overview/ClusterOverview'
import { Filters } from '@/features/resources/Filters'
import { ResourceTable } from '@/features/resources/ResourceTable'
import { usePodMetrics } from '@/features/resources/usePodMetrics'
import { useStorageSummary } from '@/features/storage/useStorageSummary'
import { usePaneCluster, usePaneSubscription } from '@/features/resources/useSubscription'
import { cn } from '@/lib/utils'
import { MIN_PANE_SIZE, usePane, usePanes } from '@/state/panes'
import type { ObjectRef } from '@/transport/types'

/**
 * The workspace (spec §6.2): up to four panes side by side ('h') or stacked
 * ('v'), each with its own cluster, type, filters and guards. Splitters
 * resize them (at least MIN_PANE_SIZE px); the last pane takes the rest.
 */
export function Workspace() {
  const ids = usePanes((s) => s.panes.map((p) => p.id).join(' '))
  const dir = usePanes((s) => s.splitDir)
  const sizes = usePanes((s) => s.paneSizes)
  const setPaneSize = usePanes((s) => s.setPaneSize)
  const paneIds = ids ? ids.split(' ') : []
  const els = useRef(new Map<string, HTMLElement>())
  const horizontal = dir === 'h'
  return (
    <div className={cn('flex min-h-0 min-w-0 flex-1 overflow-auto', !horizontal && 'flex-col')}>
      {paneIds.map((id, i) => {
        const last = i === paneIds.length - 1
        const size = last ? undefined : sizes[id]
        return (
          <Fragment key={id}>
            <div
              ref={(el) => {
                if (el) els.current.set(id, el)
                else els.current.delete(id)
              }}
              className={cn('flex min-h-0 min-w-0', size === undefined && 'flex-1')}
              // Never below MIN_PANE_SIZE; a stored size shrinks to fit a smaller window.
              style={{
                [horizontal ? 'minWidth' : 'minHeight']: MIN_PANE_SIZE,
                ...(size !== undefined && { flex: `0 1 ${size}px` }),
              }}
            >
              <PaneView paneId={id} closable={paneIds.length > 1} />
            </div>
            {!last && (
              <Splitter
                label="Resize pane"
                orientation={horizontal ? 'vertical' : 'horizontal'}
                min={MIN_PANE_SIZE}
                max={4000}
                value={sizes[id]}
                measure={() => {
                  const el = els.current.get(id)
                  return (horizontal ? el?.offsetWidth : el?.offsetHeight) ?? MIN_PANE_SIZE
                }}
                onChange={(px) => setPaneSize(id, px)}
                className={horizontal ? 'border-l' : 'border-t'}
              />
            )}
          </Fragment>
        )
      })}
    </div>
  )
}

/**
 * One pane: cluster header (name + production accent), then the pane's view
 * (spec §6.4): the cluster Overview, Applications, or filters and the live
 * table of a resource type.
 */
export function PaneView({ paneId, closable = false }: { paneId: string; closable?: boolean }) {
  const clusters = useClusterStore()
  const cluster = usePaneCluster(paneId)
  const info = useStore(clusters, (s) => s.clusters.find((c) => c.id === cluster))
  const loaded = useStore(clusters, (s) => s.loaded)
  const connectError = useStore(clusters, (s) => (cluster ? s.connectErrors[cluster] : undefined))
  const pane = usePane(paneId)
  const update = usePanes((s) => s.update)
  const { state, error, loading } = usePaneSubscription(paneId)
  const [bulkDelete, setBulkDelete] = useState<ObjectRef[] | null>(null)

  // Namespaces and selection belong to a cluster. An explicit cluster change
  // resets them in the store (patchPane); a pane that follows the focused
  // cluster (no cluster of its own) resets them here.
  const prevCluster = useRef(cluster)
  const followsFocus = !pane?.cluster
  useEffect(() => {
    if (prevCluster.current !== cluster) {
      prevCluster.current = cluster
      if (followsFocus)
        update(paneId, { namespaces: [], selection: null, sort: null, hiddenColumns: [], gpuFilter: undefined })
    }
  }, [cluster, paneId, update, followsFocus])

  const usable = useClusterUsable(cluster)
  const focused = usePanes((s) => s.focused === paneId)
  const compare = pane?.compareClusters
  const compareNames = useStore(clusters, (s) =>
    (compare ?? []).map((id) => shortName(s.clusters.find((c) => c.id === id)?.name ?? id)).join(', '),
  )
  const connect = useStore(clusters, (s) => s.connect)

  let body
  if (!loaded) body = <Centered>Loading kubeconfig contexts…</Centered>
  // No cluster chosen yet: list them all here, not only in the catalog.
  else if (!info) body = <ClusterPicker store={clusters} />
  else if (!usable)
    body = (
      <ConnectPlaceholder
        id={info.id}
        name={info.name}
        connecting={info.state === 'connecting'}
        error={connectError?.message ?? info.message}
        onConnect={() => void connect(info.id, { focus: false })}
      />
    )
  else if (pane?.view === 'overview') body = <ClusterOverview paneId={paneId} />
  else if (pane?.view === 'applications') body = <ApplicationsView paneId={paneId} />
  else if (!pane?.gvr) body = <Centered>Pick an entry in the cluster's navigation tree.</Centered>
  else
    body = (
      <>
        <Filters paneId={paneId} selectorError={error?.code === 'invalid' ? error : null} />
        {error && error.code !== 'invalid' ? (
          <Centered>
            <span role="alert" className={error.code === 'forbidden' ? 'text-status-warn' : 'text-status-error'}>
              {error.code === 'forbidden' ? `No permission: ${error.message}` : error.message}
            </span>
          </Centered>
        ) : (
          <PaneTable
            // A new resource type or cluster is a new table: row selection
            // and scroll position start fresh (sort/columns reset in the pane).
            key={`${cluster}|${pane.gvr.group}/${pane.gvr.version}/${pane.gvr.resource}`}
            paneId={paneId}
            state={state}
            loading={loading}
            onSelect={(ref) => update(paneId, { selection: ref })}
            readOnly={info.tags.readOnly}
            onDeleteSelected={setBulkDelete}
          />
        )}
      </>
    )

  return (
    <section
      aria-label={`Pane ${info ? info.name : 'no cluster'}`}
      className={cn('flex min-w-0 flex-1 flex-col', closable && focused && 'ring-1 ring-primary/40 ring-inset')}
      data-pane-id={paneId}
      data-focused={focused || undefined}
      data-production={info?.tags.production || undefined}
      onPointerDownCapture={() => {
        if (!focused) usePanes.getState().focus(paneId)
      }}
    >
      <div
        className={cn(
          'flex h-9 shrink-0 items-center gap-2 border-b px-3 text-sm',
          info?.tags.production && 'border-t-2 border-t-production',
        )}
      >
        <HistoryButtons paneId={paneId} />
        {info ? (
          <>
            <span aria-hidden className={cn('size-2 rounded-full', HEALTH_DOT_CLASS[info.state])} />
            <span className="truncate font-medium" title={info.name}>
              {shortName(info.name)}
            </span>
            <span className="text-xs text-muted-foreground">{STATE_LABEL[info.state]}</span>
            {info.tags.production && (
              <span className="rounded bg-production/15 px-1.5 text-xs font-medium text-production">production</span>
            )}
            {info.tags.readOnly && <span className="text-xs text-muted-foreground">read-only</span>}
            {usable && (
              <Button
                variant="ghost"
                size="icon"
                className="size-6 text-muted-foreground hover:text-status-error"
                aria-label={`Disconnect ${info.name}`}
                title="Disconnect"
                onClick={() => void clusters.getState().disconnect(info.id)}
              >
                <Unplug />
              </Button>
            )}
          </>
        ) : (
          <span className="text-muted-foreground">No cluster selected</span>
        )}
        {closable && (
          <Button
            variant="ghost"
            size="icon"
            className="ml-auto size-6"
            aria-label="Close pane"
            title="Close pane (⌘W)"
            onClick={() => usePanes.getState().closePane(paneId)}
          >
            <X />
          </Button>
        )}
      </div>
      {compare && compare.length > 1 && (
        <div className="flex shrink-0 items-center gap-2 border-b bg-accent/40 px-3 py-1 text-xs">
          <Merge aria-hidden className="size-3.5" />
          <span className="truncate" title={compareNames}>
            Comparing {compare.length} clusters: {compareNames}
          </span>
          <Button
            variant="ghost"
            size="sm"
            className="ml-auto h-6 px-2 text-xs"
            onClick={() => update(paneId, { compareClusters: undefined })}
          >
            Stop comparing
          </Button>
        </div>
      )}
      {body}
      {bulkDelete && info && (
        <ConfirmDeleteDialog
          open
          targets={bulkDelete}
          production={info.tags.production}
          readOnly={info.tags.readOnly}
          onOpenChange={(o) => !o && setBulkDelete(null)}
        />
      )}
    </section>
  )
}

/**
 * PaneTable is the pane's live table plus what only a mounted table needs:
 * the cluster's types (Controlled By links) and, for Pods, metrics-server
 * usage polled while it is shown.
 */
function PaneTable(props: Omit<ComponentProps<typeof ResourceTable>, 'types' | 'metrics' | 'volumes'>) {
  const cluster = usePaneCluster(props.paneId)
  const usable = useClusterUsable(cluster)
  const discovery = useDiscovery(cluster, usable)
  const metrics = usePodMetrics(props.paneId)
  const pane = usePane(props.paneId)
  const pvcs = pane?.view === 'resources' && pane.gvr?.group === '' && pane.gvr.resource === 'persistentvolumeclaims'
  const storage = useStorageSummary(cluster, pvcs)
  return <ResourceTable {...props} types={discovery?.types} metrics={metrics} volumes={pvcs ? storage.data?.volumes : null} />
}

/** Back (⌘[) and forward (⌘]) through the pane's link history. */
function HistoryButtons({ paneId }: { paneId: string }) {
  const canBack = usePanes((s) => (s.history[paneId]?.back.length ?? 0) > 0)
  const canForward = usePanes((s) => (s.history[paneId]?.forward.length ?? 0) > 0)
  const back = usePanes((s) => s.back)
  const forward = usePanes((s) => s.forward)
  if (!canBack && !canForward) return null
  return (
    <span className="-ml-1 flex">
      <Button
        variant="ghost"
        size="icon"
        className="size-6"
        aria-label="Back"
        title="Back (⌘[)"
        disabled={!canBack}
        onClick={() => back(paneId)}
      >
        <ChevronLeft />
      </Button>
      <Button
        variant="ghost"
        size="icon"
        className="size-6"
        aria-label="Forward"
        title="Forward (⌘])"
        disabled={!canForward}
        onClick={() => forward(paneId)}
      >
        <ChevronRight />
      </Button>
    </span>
  )
}

/**
 * ConnectPlaceholder stands in for a pane whose cluster is not live and
 * ready. Connecting is always an explicit user action.
 */
function ConnectPlaceholder({
  id,
  name,
  connecting,
  error,
  onConnect,
}: {
  id: string
  name: string
  connecting: boolean
  error?: string
  onConnect: () => void
}) {
  // The remembered cluster first, then every other cluster to pick from.
  const clusters = useClusterStore()
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-auto">
      <div className="mx-6 mt-6 flex flex-wrap items-center gap-3 rounded-md border p-3 text-sm">
        <span className="grid min-w-0 flex-1 gap-0.5">
          <span className="truncate font-medium" title={name}>
            {shortName(name)}
          </span>
          <span className="text-xs text-muted-foreground">
            {connecting ? 'Connecting…' : 'Not connected. Nothing is contacted until you connect.'}
          </span>
          {error && (
            <span role="alert" className="text-xs break-words text-status-error">
              Could not connect: {error}
            </span>
          )}
        </span>
        <Button size="sm" aria-label={`Connect ${name}`} disabled={connecting} onClick={onConnect}>
          {connecting ? 'Connecting…' : 'Connect'}
        </Button>
      </div>
      <ClusterPicker store={clusters} exclude={id} />
    </div>
  )
}

function Centered({ children }: { children: ReactNode }) {
  return (
    <div className="flex flex-1 items-center justify-center p-6 text-center text-sm text-muted-foreground">
      {children}
    </div>
  )
}
