import { RefreshCw } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { useNodeMetrics, withUsage } from '@/features/resources/usePodMetrics'
import type { Polled } from '@/features/resources/usePolledCall'
import { cn } from '@/lib/utils'
import type { ResourceSummary } from '@/transport/types'
import { ResourcesCard } from './ResourcesCard'

/**
 * NodeResourcesSection is the Resources card of a node's detail (spec §6.1),
 * with the node's current usage, polled while the card is shown.
 */
export function NodeResourcesSection({
  cluster,
  node,
  resources,
}: {
  cluster: string
  node: string
  resources: Polled<ResourceSummary>
}) {
  const usable = useClusterUsable(cluster)
  const metrics = useNodeMetrics(cluster)
  // A failure that halted the usage polling is retried only by hand.
  const refreshAll = () => {
    refresh()
    metrics.refresh()
  }
  const { data, error, busy, refresh } = resources
  return (
    <section aria-label="Resources" className="grid gap-2 border-b p-3 text-xs">
      <div className="flex items-center">
        <h3 className="font-semibold tracking-wide text-muted-foreground uppercase">Resources</h3>
        <Button
          variant="ghost"
          size="icon-xs"
          className="ml-auto"
          aria-label="Refresh resources"
          disabled={!usable || busy}
          onClick={refreshAll}
        >
          <RefreshCw aria-hidden className={cn(busy && 'animate-spin')} />
        </Button>
      </div>
      {!usable ? (
        <p className="text-muted-foreground">Not connected: resources show once the cluster is connected.</p>
      ) : (
        <>
          {error && <p className="text-status-error">Could not load resources: {error.message}</p>}
          {data ? (
            <ResourcesCard summary={withUsage(data, metrics.usage?.[node])} />
          ) : (
            !error && <p className="text-muted-foreground">Loading resources…</p>
          )}
          {metrics.error && <p className="text-status-warn">Usage unavailable: {metrics.error.message}</p>}
          {metrics.usage && !metrics.usage[node] && (
            <p className="text-muted-foreground">No usage reported by metrics-server for this node.</p>
          )}
        </>
      )}
    </section>
  )
}
