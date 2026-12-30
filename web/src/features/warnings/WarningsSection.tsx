import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { useDiscovery } from '@/features/nav/discovery'
import { LinkCell } from '@/features/resources/cells/LinkCell'
import { kindTarget, openObject } from '@/features/resources/links'
import { formatAge, useNow } from '@/lib/age'
import { useWarnings } from './useWarnings'

/** How many warned objects the Overview lists. */
const SHOWN = 20

/**
 * WarningsSection is the Overview's recent Warning events: how many there
 * were in the last hour, and the objects they are about, newest first, each
 * linking to the object when the cluster serves its kind.
 */
export function WarningsSection({ paneId, cluster }: { paneId: string; cluster: string }) {
  const usable = useClusterUsable(cluster)
  const types = useDiscovery(cluster, usable)?.types
  const { data, error } = useWarnings(cluster, [])
  const now = useNow()
  const objects = data?.objects ?? []
  return (
    <section aria-label="Warning events" className="grid gap-2 text-xs">
      <h3 className="font-semibold tracking-wide text-muted-foreground uppercase">
        Warning events{data ? ` (${data.total})` : ''}
      </h3>
      {error && (
        <p role="status" className="text-status-error">
          Could not load warning events: {error.message}
        </p>
      )}
      {!data && !error && <p className="text-muted-foreground">Loading warning events…</p>}
      {data?.syncing && <p className="text-muted-foreground">Still loading events…</p>}
      {data && !data.syncing && objects.length === 0 && <p className="text-muted-foreground">No warning events in the last hour.</p>}
      {objects.length > 0 && (
        <ul className="grid gap-1">
          {objects.slice(0, SHOWN).map((w) => {
            const target = kindTarget(types, w.apiVersion, w.kind)
            const text = `${w.kind} ${w.namespace ? `${w.namespace}/` : ''}${w.name}`
            return (
              <li key={`${w.apiVersion}/${w.kind}/${w.namespace}/${w.name}/${w.uid}`} className="flex items-baseline gap-2">
                <span className="max-w-[40%] shrink-0">
                  <LinkCell
                    text={text}
                    onOpen={target ? () => openObject(paneId, cluster, target, w.namespace, w.name) : undefined}
                  />
                </span>
                <span className="font-medium text-status-warn">{w.reason}</span>
                <span className="truncate" title={w.message}>
                  {w.message}
                </span>
                <span className="ml-auto shrink-0 text-muted-foreground tabular-nums">
                  {w.count > 1 && `×${w.count} · `}
                  {formatAge(new Date(w.lastSeen), new Date(now))}
                </span>
              </li>
            )
          })}
        </ul>
      )}
      {objects.length > SHOWN && <p className="text-muted-foreground">and {objects.length - SHOWN} more objects</p>}
    </section>
  )
}
