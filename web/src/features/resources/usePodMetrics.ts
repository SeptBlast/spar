import { useEffect, useState, useSyncExternalStore } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { usePane } from '@/state/panes'
import { toSparError, type SparError } from '@/transport/transport'
import type { GVR, Usage } from '@/transport/types'
import { usePaneCluster } from './useSubscription'

/** How often the Pods table polls metrics-server (spec §6.5). */
export const METRICS_POLL_MS = 30_000

/** Current pod usage for a table: keyed "namespace/name". */
export interface PodMetrics {
  usage: Record<string, Usage> | null
  error: SparError | null
}

const NONE: PodMetrics = { usage: null, error: null }

export function isPodsGVR(gvr: GVR | null | undefined): boolean {
  return !!gvr && gvr.group === '' && gvr.resource === 'pods'
}

function subscribeVisibility(cb: () => void) {
  document.addEventListener('visibilitychange', cb)
  return () => document.removeEventListener('visibilitychange', cb)
}

/** useDocumentVisible is true while the window is not hidden. */
export function useDocumentVisible(): boolean {
  return useSyncExternalStore(
    subscribeVisibility,
    () => document.visibilityState !== 'hidden',
    () => true,
  )
}

/**
 * usePodMetrics polls PodMetrics every 30s for a pane's Pods table, scoped
 * to the pane's namespaces (empty: all). It runs only while the component
 * using it is mounted, the pane shows Pods, the cluster is usable (it never
 * connects) and the window is visible; becoming visible polls at once.
 * Results from a previous cluster or namespace set are never shown.
 */
export function usePodMetrics(paneId: string): PodMetrics {
  const transport = useTransport()
  const pane = usePane(paneId)
  const cluster = usePaneCluster(paneId)
  const usable = useClusterUsable(cluster)
  const visible = useDocumentVisible()
  const pods = pane?.view === 'resources' && isPodsGVR(pane.gvr)
  const key = pods && usable && cluster ? JSON.stringify([cluster, pane?.namespaces ?? []]) : null
  const [state, setState] = useState<{ key: string | null } & PodMetrics>({ key: null, ...NONE })

  useEffect(() => {
    if (key === null || !visible) return
    const [id, namespaces] = JSON.parse(key) as [string, string[]]
    let cancelled = false
    const poll = () => {
      transport.call('PodMetrics', id, namespaces).then(
        (usage) => !cancelled && setState({ key, usage: usage ?? {}, error: null }),
        (e: unknown) => !cancelled && setState({ key, usage: null, error: toSparError(e) }),
      )
    }
    poll()
    const timer = setInterval(poll, METRICS_POLL_MS)
    return () => {
      cancelled = true
      clearInterval(timer)
    }
  }, [transport, key, visible])

  if (key === null || state.key !== key) return NONE
  return { usage: state.usage, error: state.error }
}
