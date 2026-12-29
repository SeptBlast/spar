import { isCancelled, toSparError } from '@/transport/transport'

/** The text to show for a failed call; null when the user cancelled it. */
export function errorText(reason: unknown): string | null {
  return isCancelled(reason) ? null : toSparError(reason).message
}

/** "namespace/name", or the name of a cluster-scoped object. */
export function objectLabel(r: { namespace: string; name: string }): string {
  return r.namespace ? `${r.namespace}/${r.name}` : r.name
}
