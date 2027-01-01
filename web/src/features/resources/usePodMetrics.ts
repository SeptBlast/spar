import { useCallback, useMemo, useRef } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { isUsable } from '@/features/clusters/clusterStore'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { isNodes } from '@/features/shells/kinds'
import { useAppSettings } from '@/features/settings/appSettings'
import { usePane } from '@/state/panes'
import { toSparError, type SparError } from '@/transport/transport'
import type { GVR, ObjectRef, ResourceSummary, Usage } from '@/transport/types'
import { haltsPolling, usePolledCall, type Polled } from './usePolledCall'
import { usePaneCluster } from './useSubscription'

/** The default metrics-server poll interval (spec §6.5); a setting. */
export const METRICS_POLL_MS = 30_000

/** Current usage from metrics-server. */
export interface Metrics {
  /**
   * Keyed metricsKey() in a table; for one cluster "namespace/name" (pods),
   * node name or container name.
   */
  usage: Record<string, Usage> | null
  error: SparError | null
  /** The cluster `error` came from (tables only). */
  errorCluster?: string
}

/** The usage key of a table row; clusters may hold same-named pods. */
export function metricsKey(cluster: string, namespace: string, name: string): string {
  return `${cluster}/${namespace}/${name}`
}

export function isPodsGVR(gvr: GVR | null | undefined): boolean {
  return !!gvr && gvr.group === '' && gvr.resource === 'pods'
}

type Failure = { cluster: string; error: SparError }

/** The clusters a pane's table shows that can be asked now. */
export function useTableClusters(paneId: string): string[] {
  const pane = usePane(paneId)
  const cluster = usePaneCluster(paneId)
  const compare = pane?.compareClusters
  const wanted = compare && compare.length > 1 ? compare : cluster ? [cluster] : []
  const usable = useStore(useClusterStore(), (s) => JSON.stringify(wanted.filter((id) => isUsable(s, id))))
  return useMemo(() => JSON.parse(usable) as string[], [usable])
}

/**
 * useEachCluster returns a poll of several clusters as one call of
 * usePolledCall. A cluster whose error haltsPolling is not asked again while
 * the key stays; with none left to ask the call fails, which stops the timer.
 */
export function useEachCluster() {
  const halted = useRef<{ key: string; errors: Map<string, SparError> }>({ key: '', errors: new Map() })
  return useCallback(async (key: string, ids: string[], one: (id: string) => Promise<void>) => {
    if (halted.current.key !== key) halted.current = { key, errors: new Map() }
    const { errors } = halted.current
    let failure: Failure | undefined
    await Promise.all(
      ids.map(async (id) => {
        let error = errors.get(id)
        if (!error) {
          try {
            return await one(id)
          } catch (e) {
            error = toSparError(e)
            if (haltsPolling(error)) errors.set(id, error)
          }
        }
        failure ??= { cluster: id, error }
      }),
    )
    if (failure && errors.size === ids.length) throw failure.error
    return failure
  }, [])
}

/**
 * useTableMetrics polls PodMetrics every 30s for a pane's Pods table, scoped
 * to the pane's namespaces (empty: all), or NodeMetrics for its Nodes table,
 * while the pane shows one of them: once per usable cluster of a merged
 * compare. See useNamespaceMetrics for when it
 * polls. A cluster that rejects credentials or is unreachable is not asked
 * again until it leaves and rejoins the usable set.
 */
export function useTableMetrics(paneId: string): Metrics {
  const transport = useTransport()
  const pane = usePane(paneId)
  const ids = useTableClusters(paneId)
  const shows = pane?.view === 'resources' ? pane.gvr : null
  const method = isPodsGVR(shows) ? 'PodMetrics' : shows && isNodes(shows) ? 'NodeMetrics' : null
  // Nodes are cluster-scoped: the pane's namespaces do not change their usage.
  const namespaces = method === 'PodMetrics' ? (pane?.namespaces ?? []) : []
  const key = method && ids.length > 0 ? JSON.stringify([method, ids, namespaces]) : null

  const eachCluster = useEachCluster()
  const fetch = useCallback(
    async (key: string) => {
      const [method, ids, namespaces] = JSON.parse(key) as ['PodMetrics' | 'NodeMetrics', string[], string[]]
      const usage: Record<string, Usage> = {}
      const failure = await eachCluster(key, ids, async (id) => {
        if (method === 'PodMetrics') {
          const pods = (await transport.call(method, id, namespaces)) ?? {}
          for (const [k, u] of Object.entries(pods)) usage[`${id}/${k}`] = u
        } else {
          const nodes = (await transport.call(method, id)) ?? {}
          for (const [name, u] of Object.entries(nodes)) usage[metricsKey(id, '', name)] = u
        }
      })
      return { usage, failure }
    },
    [transport, eachCluster],
  )
  const pollMs = useAppSettings((s) => s.metricsPollSeconds) * 1000
  const { data, error } = usePolledCall(key, fetch, pollMs)
  if (error) return { usage: null, error }
  return { usage: data?.usage ?? null, error: data?.failure?.error ?? null, errorCluster: data?.failure?.cluster }
}

/**
 * useNamespaceMetrics polls PodMetrics(cluster, namespaces) every 30s, keyed
 * "namespace/name", while `enabled` and the cluster is usable (it never
 * connects); see usePolledCall for visibility, overlap and errors.
 */
export function useNamespaceMetrics(cluster: string | null | undefined, namespaces: string[], enabled: boolean): Metrics {
  const transport = useTransport()
  const usable = useClusterUsable(cluster)
  const key = enabled && usable && cluster ? JSON.stringify([cluster, namespaces]) : null
  const fetch = useCallback(
    async (key: string) => {
      const [id, namespaces] = JSON.parse(key) as [string, string[]]
      return (await transport.call('PodMetrics', id, namespaces)) ?? {}
    },
    [transport],
  )
  const pollMs = useAppSettings((s) => s.metricsPollSeconds) * 1000
  const { data, error } = usePolledCall(key, fetch, pollMs)
  return { usage: error ? null : data, error }
}

/** useNodeMetrics polls NodeMetrics, keyed by node name; like useNamespaceMetrics. */
export function useNodeMetrics(cluster: string): Metrics & Pick<Polled<unknown>, 'refresh'> {
  const transport = useTransport()
  const usable = useClusterUsable(cluster)
  const fetch = useCallback(async (id: string) => (await transport.call('NodeMetrics', id)) ?? {}, [transport])
  const pollMs = useAppSettings((s) => s.metricsPollSeconds) * 1000
  const { data, error, refresh } = usePolledCall(usable ? cluster : null, fetch, pollMs)
  return { usage: error ? null : data, error, refresh }
}

/** useContainerMetrics polls one pod's usage, keyed by container name; like useNamespaceMetrics. */
export function useContainerMetrics(ref: ObjectRef, enabled: boolean): Metrics {
  const transport = useTransport()
  const usable = useClusterUsable(ref.cluster)
  const fetch = useCallback(
    async (key: string) => (await transport.call('ContainerMetrics', JSON.parse(key) as ObjectRef)) ?? {},
    [transport],
  )
  const pollMs = useAppSettings((s) => s.metricsPollSeconds) * 1000
  const { data, error } = usePolledCall(enabled && usable ? JSON.stringify(ref) : null, fetch, pollMs)
  return { usage: error ? null : data, error }
}

/** The summary with `usage` filled into its CPU and memory lines. */
export function withUsage(summary: ResourceSummary, usage: Usage | undefined): ResourceSummary {
  if (!usage) return summary
  return {
    ...summary,
    lines: (summary.lines ?? []).map((l) =>
      l.name === 'cpu' ? { ...l, usage: usage.cpu } : l.name === 'memory' ? { ...l, usage: usage.memory } : l,
    ),
  }
}
