import { ChevronLeft, ChevronRight } from 'lucide-react'
import { useEffect, useRef, useState, type ComponentProps, type ReactNode } from 'react'
import { useStore } from 'zustand'
import { useClusterStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { ConfirmDeleteDialog } from '@/features/actions/ConfirmDeleteDialog'
import { HEALTH_DOT_CLASS, shortName, STATE_LABEL } from '@/features/clusters/health'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { useDiscovery } from '@/features/nav/discovery'
import { ApplicationsView } from '@/features/nav/ApplicationsView'
import { ClusterOverview } from '@/features/overview/ClusterOverview'
import { Filters } from '@/features/resources/Filters'
import { ResourceTable } from '@/features/resources/ResourceTable'
import { usePodMetrics } from '@/features/resources/usePodMetrics'
import { usePaneCluster, usePaneSubscription } from '@/features/resources/useSubscription'
import { cn } from '@/lib/utils'
import { usePane, usePanes } from '@/state/panes'
import type { ObjectRef } from '@/transport/types'

/**
 * The workspace pane container (spec §6.2). Task 19 renders exactly one
 * pane from state/panes.ts; Task 26 splits it into up to four.
 */
export function Workspace() {
  const paneId = usePanes((s) => s.panes[0]?.id)
  if (!paneId) return null
  return <PaneView paneId={paneId} />
}

/**
 * One pane: cluster header (name + production accent), then the pane's view
 * (spec §6.4): the cluster Overview, Applications, or filters and the live
 * table of a resource type.
 */
export function PaneView({ paneId }: { paneId: string }) {
  const clusters = useClusterStore()
  const cluster = usePaneCluster(paneId)
  const info = useStore(clusters, (s) => s.clusters.find((c) => c.id === cluster))
  const count = useStore(clusters, (s) => s.clusters.length)
  const loaded = useStore(clusters, (s) => s.loaded)
  const connectError = useStore(clusters, (s) => (cluster ? s.connectErrors[cluster] : undefined))
  const pane = usePane(paneId)
  const update = usePanes((s) => s.update)
  const { state, error, loading } = usePaneSubscription(paneId)
  const [bulkDelete, setBulkDelete] = useState<ObjectRef[] | null>(null)

  // Namespaces and selection belong to a cluster: reset them when the
  // pane's cluster changes.
  const prevCluster = useRef(cluster)
  useEffect(() => {
    if (prevCluster.current !== cluster) {
      prevCluster.current = cluster
      update(paneId, { namespaces: [], selection: null, sort: null, hiddenColumns: [], gpuFilter: undefined })
    }
  }, [cluster, paneId, update])

  const usable = useClusterUsable(cluster)
  const connect = useStore(clusters, (s) => s.connect)

  let body
  if (!loaded) body = <Centered>Loading kubeconfig contexts…</Centered>
  else if (!info)
    body = (
      <Centered>
        {count > 0 ? `${count} contexts found. Pick a cluster in the catalog to connect.` : 'No kubeconfig contexts found.'}
      </Centered>
    )
  else if (!usable)
    body = (
      <ConnectPlaceholder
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
    <section aria-label="Pane" className="flex min-w-0 flex-1 flex-col" data-pane-id={paneId}>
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
          </>
        ) : (
          <span className="text-muted-foreground">No cluster selected</span>
        )}
      </div>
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
function PaneTable(props: Omit<ComponentProps<typeof ResourceTable>, 'types' | 'metrics'>) {
  const cluster = usePaneCluster(props.paneId)
  const usable = useClusterUsable(cluster)
  const discovery = useDiscovery(cluster, usable)
  const metrics = usePodMetrics(props.paneId)
  return <ResourceTable {...props} types={discovery?.types} metrics={metrics} />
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
      <Button variant="ghost" size="icon" className="size-6" aria-label="Back" title="Back (⌘[)" disabled={!canBack} onClick={() => back(paneId)}>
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
    <div className="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center text-sm text-muted-foreground">
      {error && (
        <p role="alert" className="max-w-md break-words text-status-error">
          Could not connect: {error}
        </p>
      )}
      {connecting ? (
        <p>Connecting…</p>
      ) : (
        <Button size="sm" aria-label={`Connect ${name}`} onClick={onConnect}>
          Connect {shortName(name)}
        </Button>
      )}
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
