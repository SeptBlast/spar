import { useCallback, useRef } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { isUsable } from '@/features/clusters/clusterStore'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { haltsPolling, usePolledCall } from '@/features/resources/usePolledCall'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { useAppSettings } from '@/features/settings/appSettings'
import { usePane } from '@/state/panes'
import { toSparError, type SparError } from '@/transport/transport'
import type { StorageSummary, VolumeUsage } from '@/transport/types'

/**
 * useStorageSummary polls StorageSummary for a cluster's namespaces (empty:
 * all) at the metrics poll interval, while `enabled` and the cluster is
 * usable (it never connects).
 */
export function useStorageSummary(cluster: string | null | undefined, namespaces: string[], enabled = true) {
  const transport = useTransport()
  const usable = useClusterUsable(cluster)
  const key = enabled && usable && cluster ? JSON.stringify([cluster, namespaces]) : null
  const fetch = useCallback(
    (key: string) => {
      const [id, namespaces] = JSON.parse(key) as [string, string[]]
      return transport.call('StorageSummary', id, namespaces)
    },
    [transport],
  )
  const pollMs = useAppSettings((s) => s.metricsPollSeconds) * 1000
  return usePolledCall<StorageSummary>(key, fetch, pollMs)
}

/** The volume usage of the claims a pane's table shows. */
export interface TableVolumes {
  /** Keyed metricsKey(): merged clusters may hold same-named claims. */
  usage: Record<string, VolumeUsage>
  /** Why usage is missing or partial, from the first cluster that says so. */
  problem?: { cluster: string; message: string }
}

/**
 * useTableVolumes polls StorageSummary for a pane's PersistentVolumeClaims
 * table, once per usable cluster of a merged compare; undefined while the
 * pane shows something else or nothing has arrived. A cluster that rejects
 * credentials or is unreachable is not asked again until the scope changes.
 */
export function useTableVolumes(paneId: string): TableVolumes | undefined {
  const transport = useTransport()
  const pane = usePane(paneId)
  const cluster = usePaneCluster(paneId)
  const claims = pane?.view === 'resources' && pane.gvr?.group === '' && pane.gvr.resource === 'persistentvolumeclaims'
  const compare = pane?.compareClusters
  const wanted = compare && compare.length > 1 ? compare : cluster ? [cluster] : []
  const usable = useStore(useClusterStore(), (s) => JSON.stringify(wanted.filter((id) => isUsable(s, id))))
  const key = claims && usable !== '[]' ? JSON.stringify([JSON.parse(usable), pane?.namespaces ?? []]) : null

  const halted = useRef<{ key: string; errors: Map<string, SparError> }>({ key: '', errors: new Map() })
  const fetch = useCallback(
    async (key: string) => {
      const [ids, namespaces] = JSON.parse(key) as [string[], string[]]
      if (halted.current.key !== key) halted.current = { key, errors: new Map() }
      const { errors } = halted.current
      const out: TableVolumes = { usage: {} }
      const problems = await Promise.all(
        ids.map(async (id) => {
          let error = errors.get(id)
          if (!error) {
            try {
              const sum = await transport.call('StorageSummary', id, namespaces)
              for (const [k, v] of Object.entries(sum.volumes)) out.usage[`${id}/${k}`] = v
              return sum.usageError
            } catch (e) {
              error = toSparError(e)
              if (haltsPolling(error)) errors.set(id, error)
            }
          }
          return error.message
        }),
      )
      const first = problems.findIndex(Boolean)
      if (first >= 0) out.problem = { cluster: ids[first], message: problems[first]! }
      // Nothing left to ask: fail the call, which stops the timer.
      if (ids.length > 0 && errors.size === ids.length) throw errors.get(ids[0])!
      return out
    },
    [transport],
  )
  const pollMs = useAppSettings((s) => s.metricsPollSeconds) * 1000
  const { data, error } = usePolledCall(key, fetch, pollMs)
  // The error thrown is the first asked cluster's.
  if (error && key) return { usage: {}, problem: { cluster: (JSON.parse(key) as [string[]])[0][0], message: error.message } }
  return data ?? undefined
}
