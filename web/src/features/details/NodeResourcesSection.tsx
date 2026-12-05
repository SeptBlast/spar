import { RefreshCw } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import type { Polled } from '@/features/resources/usePolledCall'
import { cn } from '@/lib/utils'
import type { ResourceSummary } from '@/transport/types'
import { ResourcesCard } from './ResourcesCard'

/** NodeResourcesSection is the Resources card of a node's detail (spec §6.1). */
export function NodeResourcesSection({ cluster, resources }: { cluster: string; resources: Polled<ResourceSummary> }) {
  const usable = useClusterUsable(cluster)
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
          onClick={refresh}
        >
          <RefreshCw aria-hidden className={cn(busy && 'animate-spin')} />
        </Button>
      </div>
      {!usable ? (
        <p className="text-muted-foreground">Not connected: resources show once the cluster is connected.</p>
      ) : (
        <>
          {error && <p className="text-status-error">Could not load resources: {error.message}</p>}
          {data ? <ResourcesCard summary={data} /> : !error && <p className="text-muted-foreground">Loading resources…</p>}
        </>
      )}
    </section>
  )
}
