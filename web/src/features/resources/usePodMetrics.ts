import { useCallback, useRef } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { isUsable } from '@/features/clusters/clusterStore'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { useAppSettings } from '@/features/settings/appSettings'
import { usePane } from '@/state/panes'
import { toSparError, type SparError } from '@/transport/transport'
import type { GVR, Usage } from '@/transport/types'
import { haltsPolling, usePolledCall } from './usePolledCall'
import { usePaneCluster } from './useSubscription'

/** The default metrics-server poll interval (spec §6.5); a setting. */
export const METRICS_POLL_MS = 30_000

/** Current pod usage. */
export interface PodMetrics {
  /** Keyed metricsKey() in a table, "namespace/name" for one cluster. */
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

/**
 * usePodMetrics polls PodMetrics every 30s for a pane's Pods table, scoped
 * to the pane's namespaces (empty: all), while the pane shows Pods: once per
 * usable cluster of a merged compare. See useNamespaceMetrics for when it
 * polls. A cluster that rejects credentials or is unreachable is not asked
 * again until it leaves and rejoins the usable set.
 */
export function usePodMetrics(paneId: string): PodMetrics {
  const transport = useTransport()
  const pane = usePane(paneId)
  const cluster = usePaneCluster(paneId)
  const pods = pane?.view === 'resources' && isPodsGVR(pane.gvr)
  const compare = pane?.compareClusters
  const wanted = compare && compare.length > 1 ? compare : cluster ? [cluster] : []
  const usable = useStore(useClusterStore(), (s) => JSON.stringify(wanted.filter((id) => isUsable(s, id))))
  const key = pods && usable !== '[]' ? JSON.stringify([JSON.parse(usable), pane?.namespaces ?? []]) : null

  const halted = useRef<{ key: string; errors: Map<string, SparError> }>({ key: '', errors: new Map() })
  const fetch = useCallback(
    async (key: string) => {
      const [ids, namespaces] = JSON.parse(key) as [string[], string[]]
      if (halted.current.key !== key) halted.current = { key, errors: new Map() }
      const { errors } = halted.current
      const usage: Record<string, Usage> = {}
      let failure: Failure | undefined
      await Promise.all(
        ids.map(async (id) => {
          let error = errors.get(id)
          if (!error) {
            try {
              const pods = (await transport.call('PodMetrics', id, namespaces)) ?? {}
              for (const [k, u] of Object.entries(pods)) usage[`${id}/${k}`] = u
              return
            } catch (e) {
              error = toSparError(e)
              if (haltsPolling(error)) errors.set(id, error)
            }
          }
          failure ??= { cluster: id, error }
        }),
      )
      // Nothing left to ask: fail the call, which stops the timer.
      if (failure && errors.size === ids.length) throw failure.error
      return { usage, failure }
    },
    [transport],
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
export function useNamespaceMetrics(cluster: string | null | undefined, namespaces: string[], enabled: boolean): PodMetrics {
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
