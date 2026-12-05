import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { useAppSettings } from '@/features/settings/appSettings'
import { usePane } from '@/state/panes'
import { toSparError, type SparError } from '@/transport/transport'
import type { GVR, Usage } from '@/transport/types'
import { usePaneCluster } from './useSubscription'

/** The default metrics-server poll interval (spec §6.5); a setting. */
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
 * to the pane's namespaces (empty: all), while the pane shows Pods. See
 * useNamespaceMetrics for when it polls.
 */
export function usePodMetrics(paneId: string): PodMetrics {
  const pane = usePane(paneId)
  const cluster = usePaneCluster(paneId)
  const pods = pane?.view === 'resources' && isPodsGVR(pane.gvr)
  return useNamespaceMetrics(cluster, pane?.namespaces ?? [], pods)
}

/**
 * useNamespaceMetrics polls PodMetrics(cluster, namespaces) every 30s. It
 * runs only while the component using it is mounted, `enabled` is set, the
 * cluster is usable (it never connects) and the window is visible;
 * becoming visible polls at once. Calls never overlap: the next poll waits
 * for the previous one to settle. Results from a previous cluster or
 * namespace set are never shown.
 */
export function useNamespaceMetrics(cluster: string | null | undefined, namespaces: string[], enabled: boolean): PodMetrics {
  const transport = useTransport()
  const usable = useClusterUsable(cluster)
  const visible = useDocumentVisible()
  const key = enabled && usable && cluster ? JSON.stringify([cluster, namespaces]) : null
  const [state, setState] = useState<{ key: string | null } & PodMetrics>({ key: null, ...NONE })

  // Latest request number across effect runs: a response is applied only
  // if no newer request was started since (stale answers are dropped).
  const seq = useRef(0)

  useEffect(() => {
    if (key === null || !visible) return
    const [id, namespaces] = JSON.parse(key) as [string, string[]]
    let cancelled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    // One call at a time: the next poll is scheduled only once this one
    // settles, so a slow metrics-server never stacks requests.
    const poll = () => {
      const n = ++seq.current
      const done = (next: PodMetrics) => {
        if (cancelled || n !== seq.current) return
        setState({ key, ...next })
        timer = setTimeout(poll, useAppSettings.getState().metricsPollSeconds * 1000)
      }
      transport.call('PodMetrics', id, namespaces).then(
        (usage) => done({ usage: usage ?? {}, error: null }),
        (e: unknown) => done({ usage: null, error: toSparError(e) }),
      )
    }
    poll()
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [transport, key, visible])

  if (key === null || state.key !== key) return NONE
  return { usage: state.usage, error: state.error }
}
