import { ChevronLeft, ChevronRight, Merge, Unplug, X } from 'lucide-react'
import { Fragment, lazy, Suspense, useEffect, useRef, useState, type ComponentProps, type ReactNode } from 'react'
import { useStore } from 'zustand'
import { useClusterStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { ConfirmDeleteDialog } from '@/features/actions/ConfirmDeleteDialog'
import { ClusterPicker } from '@/features/catalog/ClusterPicker'
import { HEALTH_DOT_CLASS, shortName, STATE_LABEL } from '@/features/clusters/health'
import { isViewable } from '@/features/clusters/clusterStore'
import { useClusterUsable, useClusterViewable } from '@/features/clusters/useClusterUsable'
import { CostView } from '@/features/cost/CostView'
import { DriftView } from '@/features/gitops/DriftView'
import { useDiscovery } from '@/features/nav/discovery'
import { usePaneTypeGuard } from '@/features/nav/usePanesFollowCatalog'
import { Splitter } from '@/features/layout/Splitter'
import { ApplicationsView } from '@/features/nav/ApplicationsView'
import { ClusterOverview } from '@/features/overview/ClusterOverview'
import { Filters } from '@/features/resources/Filters'
import { ResourceTable } from '@/features/resources/ResourceTable'
import { useTableGpus } from '@/features/gpu/useTableGpus'
import { useTableMetrics } from '@/features/resources/usePodMetrics'
import { useTableVolumes } from '@/features/storage/useStorageSummary'
import { usePodWarnings } from '@/features/warnings/useWarnings'
import { usePaneCluster, usePaneSubscription } from '@/features/resources/useSubscription'
import { formatAbsolute } from '@/lib/time'
import { cn } from '@/lib/utils'
import { MIN_PANE_SIZE, usePane, usePanes } from '@/state/panes'
import type { ObjectRef } from '@/transport/types'

// The Helm views use Monaco: loaded on first use, off the startup path.
const ReleasesView = lazy(() => import('@/features/helm/ReleasesView'))
const ChartsView = lazy(() => import('@/features/helm/ChartsView'))
const helmLoading = <Centered>Loading Helm…</Centered>
// The posture view shows fixes in a Monaco diff.
const PostureView = lazy(() => import('@/features/security/PostureView'))
const VulnerabilitiesView = lazy(() => import('@/features/security/VulnerabilitiesView'))
const securityLoading = <Centered>Loading Security Center…</Centered>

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

  // Usable, or unreachable with data already on screen.
  const viewable = useClusterViewable(cluster)
  const focused = usePanes((s) => s.focused === paneId)
  const compare = pane?.compareClusters
  const all = useStore(clusters, (s) => s.clusters)
  const compareNames = (compare ?? []).map((id) => shortName(all.find((c) => c.id === id)?.name ?? id)).join(', ')
  const connect = useStore(clusters, (s) => s.connect)
  const connectErrors = useStore(clusters, (s) => s.connectErrors)
  usePaneTypeGuard(paneId)
  // A merged table lists several clusters: each is connected, or offered,
  // on its own.
  const merged = !!compare && compare.length > 1 && pane?.view === 'resources' && !!pane.gvr
  const shownClusters = merged ? compare : cluster ? [cluster] : []
  const missing = useStore(clusters, (s) =>
    merged ? compare.filter((id) => !isViewable(s, id)).join('\n') : '',
  )
  const staleIds = useStore(clusters, (s) =>
    shownClusters.filter((id) => s.stale[id] && isViewable(s, id)).join('\n'),
  )
  const missingIds = missing ? missing.split('\n') : []
  const readOnly = shownClusters.every((id) => all.find((c) => c.id === id)?.tags.readOnly)
  const clusterGuards = Object.fromEntries(
    all.map((c) => [c.id, { name: shortName(c.name), production: c.tags.production, readOnly: c.tags.readOnly }]),
  )
  const prompts = missingIds.map((id) => {
    const c = all.find((x) => x.id === id)
    return (
      <ConnectCard
        key={id}
        name={c?.name ?? id}
        connecting={c?.state === 'connecting'}
        error={connectErrors[id]?.message ?? c?.message}
        onConnect={() => void connect(id, { focus: false })}
      />
    )
  })

  let body
  if (!loaded) body = <Centered>Loading kubeconfig contexts…</Centered>
  // Repositories and charts are local: no cluster is needed to browse them.
  else if (pane?.view === 'helm-charts')
    body = (
      <Suspense fallback={helmLoading}>
        <ChartsView paneId={paneId} />
      </Suspense>
    )
  // No cluster chosen yet: list them all here, not only in the catalog.
  else if (!info) body = <ClusterPicker store={clusters} />
  else if (merged && missingIds.length === compare.length)
    body = <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-auto p-6">{prompts}</div>
  else if (!merged && !viewable)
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
  else if (pane?.view === 'gitops-drift') body = <DriftView paneId={paneId} />
  else if (pane?.view === 'cost') body = <CostView paneId={paneId} />
  else if (pane?.view === 'helm-releases')
    body = (
      <Suspense fallback={helmLoading}>
        <ReleasesView paneId={paneId} />
      </Suspense>
    )
  else if (pane?.view === 'security-posture' || pane?.view === 'security-vulnerabilities') {
    const View = pane.view === 'security-posture' ? PostureView : VulnerabilitiesView
    body = (
      <Suspense fallback={securityLoading}>
        <View key={cluster} paneId={paneId} />
      </Suspense>
    )
  } else if (!pane?.gvr) body = <Centered>Pick an entry in the cluster's navigation tree.</Centered>
  else
    body = (
      <>
        {prompts.length > 0 && <div className="flex shrink-0 flex-col gap-2 border-b px-3 py-2">{prompts}</div>}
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
            readOnly={readOnly}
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
            {viewable && (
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
      {staleIds &&
        staleIds.split('\n').map((id) => {
          const c = all.find((x) => x.id === id)
          const name = c?.name ?? id
          return (
            <div
              key={id}
              role="status"
              className="flex shrink-0 items-center gap-2 border-b bg-status-warn/10 px-3 py-1 text-xs text-status-warn"
            >
              <span className="truncate">
                {merged && `${shortName(name)}: `}Unreachable
                {c?.lastReadyAt && ` since ${formatAbsolute(new Date(c.lastReadyAt))}`} - showing cached data
              </span>
              <Button
                variant="ghost"
                size="sm"
                className="ml-auto h-6 px-2 text-xs"
                aria-label={`Reconnect ${name}`}
                disabled={c?.state === 'connecting'}
                onClick={() => void connect(id, { focus: false })}
              >
                {c?.state === 'connecting' ? 'Connecting…' : 'Reconnect'}
              </Button>
            </div>
          )
        })}
      {body}
      {bulkDelete && info && (
        <ConfirmDeleteDialog
          open
          targets={bulkDelete}
          production={info.tags.production}
          readOnly={info.tags.readOnly}
          clusterGuards={clusterGuards}
          onOpenChange={(o) => !o && setBulkDelete(null)}
        />
      )}
    </section>
  )
}

/**
 * PaneTable is the pane's live table plus what only a mounted table needs:
 * the cluster's types (Controlled By links) and, polled while it is shown,
 * metrics-server usage for Pods and Nodes, DCGM GPU utilisation for Nodes and
 * volume usage for claims.
 */
function PaneTable(props: Omit<ComponentProps<typeof ResourceTable>, 'types' | 'metrics' | 'gpus' | 'warnings' | 'volumes'>) {
  const cluster = usePaneCluster(props.paneId)
  const usable = useClusterUsable(cluster)
  const discovery = useDiscovery(cluster, usable)
  const metrics = useTableMetrics(props.paneId)
  const gpus = useTableGpus(props.paneId, props.state)
  const warnings = usePodWarnings(props.paneId)
  const volumes = useTableVolumes(props.paneId)
  return <ResourceTable {...props} types={discovery?.types} metrics={metrics} gpus={gpus} warnings={warnings} volumes={volumes} />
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
      <div className="mx-6 mt-6">
        <ConnectCard name={name} connecting={connecting} error={error} onConnect={onConnect} />
      </div>
      <ClusterPicker store={clusters} exclude={id} />
    </div>
  )
}

/** One cluster that is not connected, with its Connect button. */
function ConnectCard({
  name,
  connecting,
  error,
  onConnect,
}: {
  name: string
  connecting: boolean
  error?: string
  onConnect: () => void
}) {
  return (
    <div className="flex flex-wrap items-center gap-3 rounded-md border p-3 text-sm">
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
  )
}

function Centered({ children }: { children: ReactNode }) {
  return (
    <div className="flex flex-1 items-center justify-center p-6 text-center text-sm text-muted-foreground">
      {children}
    </div>
  )
}
