import { RefreshCw } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { Badge } from '@/features/details/overviews/kit'
import { useDiscovery, useRefreshNav } from '@/features/nav/discovery'
import { openObject } from '@/features/resources/links'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { toSparError } from '@/transport/transport'
import type { DriftItem, GitOpsDrift } from '@/transport/types'
import { isLocalDestination, servesGitOps } from './kinds'
import { HealthBadge, ResourceTree, SyncBadge } from './ResourceTree'

interface Result {
  key: string
  drift: GitOpsDrift | null
  error: string | null
}

/**
 * DriftView lists the Argo CD Applications that are out of sync, degraded or
 * missing or cannot be compared and the Flux objects that are stalled or not
 * ready, each with its controller's message. It reads when opened and on
 * Refresh, and only on a cluster that has Argo CD or Flux.
 */
export function DriftView({ paneId }: { paneId: string }) {
  const transport = useTransport()
  const cluster = usePaneCluster(paneId)
  const usable = useClusterUsable(cluster)
  const server = useStore(useClusterStore(), (s) => s.clusters.find((c) => c.id === cluster)?.server)
  const discovery = useDiscovery(cluster, usable)
  const refreshNav = useRefreshNav()
  const types = discovery?.types
  // Discovery is only known for a usable cluster.
  const installed = !!types && servesGitOps(types)
  const [round, setRound] = useState(0)
  const [result, setResult] = useState<Result | null>(null)
  const key = `${cluster}|${round}`

  useEffect(() => {
    if (!cluster || !installed) return
    let live = true
    transport.call('GitOpsDrift', cluster).then(
      (drift) => live && setResult({ key, drift, error: null }),
      (e: unknown) => live && setResult({ key, drift: null, error: toSparError(e).message }),
    )
    return () => {
      live = false
    }
  }, [transport, cluster, installed, key])

  // The last list of this cluster stays on screen while it is read again.
  // Discovery is dropped while the cluster is unreachable: the list read
  // before stays up, and goes only when the tools are known to be absent.
  const absent = !!types && !installed
  const shown = !absent && result?.key.startsWith(`${cluster}|`) ? result : null
  const loading = installed ? result?.key !== key : usable && !!discovery?.loading
  const items = shown?.drift?.items ?? []
  const errors = shown?.drift?.errors ?? []

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto text-xs">
      <div className="flex h-9 shrink-0 items-center gap-2 border-b px-3">
        <span className="font-semibold">GitOps drift</span>
        {loading && <span className="text-muted-foreground">Reading…</span>}
        <Button
          variant="ghost"
          size="xs"
          className="ml-auto"
          disabled={loading || !usable}
          onClick={() => {
            // Picks up CRDs installed since the cluster was listed.
            if (cluster && !installed) refreshNav(cluster)
            setRound((n) => n + 1)
          }}
        >
          <RefreshCw aria-hidden />
          Refresh
        </Button>
      </div>
      {discovery?.error && (
        <p role="alert" className="p-3 text-status-error">
          {discovery.error.message}
        </p>
      )}
      {!loading && absent && (
        <p className="p-6 text-center text-sm text-muted-foreground">
          Neither Argo CD nor Flux is installed on this cluster.
        </p>
      )}
      {shown?.error && (
        <p role="alert" className="p-3 text-status-error">
          {shown.error}
        </p>
      )}
      {errors.length > 0 && (
        <p role="note" className="border-b px-3 py-1.5 text-status-warn">
          Some kinds could not be listed: {errors.join('; ')}
        </p>
      )}
      {!loading && shown?.drift && items.length === 0 && (
        <p className="p-6 text-center text-sm text-muted-foreground">
          {errors.length > 0 ? 'Nothing drifted in what could be listed.' : 'Nothing has drifted.'}
        </p>
      )}
      {items.length > 0 && (
        <ul aria-label="Drifted objects" className="flex flex-col divide-y">
          {items.map((item) => (
            <Drifted
              key={`${item.kind}/${item.ref.namespace}/${item.ref.name}`}
              paneId={paneId}
              item={item}
              server={server}
            />
          ))}
        </ul>
      )}
    </div>
  )
}

function Drifted({ paneId, item, server }: { paneId: string; item: DriftItem; server: string | undefined }) {
  const { ref } = item
  const argo = ref.gvr.group === 'argoproj.io'
  return (
    <li className="grid gap-1.5 px-3 py-2">
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        <span className="text-muted-foreground">{item.kind}</span>
        <button
          type="button"
          className="truncate font-mono text-primary underline-offset-2 hover:underline"
          onClick={() => openObject(paneId, ref.cluster, { gvr: ref.gvr, namespaced: true }, ref.namespace, ref.name)}
        >
          {ref.namespace}/{ref.name}
        </button>
        {argo ? (
          <>
            <SyncBadge sync={item.sync} />
            <HealthBadge health={item.health} />
          </>
        ) : (
          <>
            {item.ready !== 'True' && item.ready !== '' && (
              <Badge
                tone={item.ready === 'False' ? 'error' : 'info'}
                label={item.ready === 'False' ? 'Not ready' : 'Reconciling'}
              />
            )}
            {item.stalled && <Badge tone="error" label="Stalled" />}
            {item.suspended && <Badge tone="warn" label="Suspended" />}
          </>
        )}
      </div>
      {item.message && <p className="break-words">{item.message}</p>}
      {!!item.resources?.length && (
        <ResourceTree
          paneId={paneId}
          cluster={ref.cluster}
          resources={item.resources}
          local={isLocalDestination(item.destination, server)}
          namespace={item.destination.namespace}
        />
      )}
    </li>
  )
}
