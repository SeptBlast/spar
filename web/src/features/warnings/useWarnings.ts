import { useCallback, useRef } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { isUsable } from '@/features/clusters/clusterStore'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { haltsPolling, usePolledCall } from '@/features/resources/usePolledCall'
import { isPodsGVR, metricsKey } from '@/features/resources/usePodMetrics'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { usePane } from '@/state/panes'
import { toSparError, type SparError } from '@/transport/transport'
import type { ObjectWarning, WarningSummary } from '@/transport/types'

/** How often Warning events are read again from the backend's informer. */
export const WARNINGS_POLL_MS = 30_000

/** The tooltip line of an object's Warning events. */
export function warningText(w: ObjectWarning): string {
  return `${w.reason}: ${w.message}${w.count > 1 ? ` (×${w.count})` : ''}`
}

/**
 * True when the events are about this object, not an earlier one of the same
 * name. The kubelet reports a static pod under its config hash (mirrorUid),
 * not the mirror pod's UID.
 */
export function sameObject(w: ObjectWarning, uid: string, mirrorUid?: string): boolean {
  return !w.uid || !uid || w.uid === uid || w.uid === mirrorUid
}

/**
 * useWarnings reads the recent Warning events of a cluster's namespaces
 * (empty: all) while `enabled` and the cluster is usable (it never connects).
 */
export function useWarnings(cluster: string | null | undefined, namespaces: string[], enabled = true) {
  const transport = useTransport()
  const usable = useClusterUsable(cluster)
  const key = enabled && usable && cluster ? JSON.stringify([cluster, namespaces]) : null
  const fetch = useCallback(
    async (key: string): Promise<WarningSummary> => {
      const [id, namespaces] = JSON.parse(key) as [string, string[]]
      return (await transport.call('Warnings', id, namespaces)) ?? { total: 0, objects: [] }
    },
    [transport],
  )
  return usePolledCall(key, fetch, WARNINGS_POLL_MS)
}

/**
 * usePodWarnings is the Warning events of the pods a pane's table shows,
 * keyed like metricsKey. A cluster that cannot list events simply has no
 * markers, and is not asked again until the pane's scope changes. The map
 * keeps its identity while nothing changed, so the table is not rebuilt.
 */
export function usePodWarnings(paneId: string): Record<string, ObjectWarning> | undefined {
  const transport = useTransport()
  const pane = usePane(paneId)
  const cluster = usePaneCluster(paneId)
  const pods = pane?.view === 'resources' && isPodsGVR(pane.gvr)
  const compare = pane?.compareClusters
  const wanted = compare && compare.length > 1 ? compare : cluster ? [cluster] : []
  const usable = useStore(useClusterStore(), (s) => JSON.stringify(wanted.filter((id) => isUsable(s, id))))
  const key = pods && usable !== '[]' ? JSON.stringify([JSON.parse(usable), pane?.namespaces ?? []]) : null

  const halted = useRef<{ key: string; ids: Set<string> }>({ key: '', ids: new Set() })
  const last = useRef<{ json: string; map: Record<string, ObjectWarning> }>({ json: '{}', map: {} })
  const fetch = useCallback(
    async (key: string) => {
      const [ids, namespaces] = JSON.parse(key) as [string[], string[]]
      if (halted.current.key !== key) halted.current = { key, ids: new Set() }
      const map: Record<string, ObjectWarning> = {}
      let failure: SparError | undefined
      await Promise.all(
        ids.map(async (id) => {
          if (halted.current.ids.has(id)) return
          try {
            const sum = await transport.call('Warnings', id, namespaces)
            for (const w of sum?.objects ?? []) {
              // Newest first: an older pod of the same name must not win.
              const k = metricsKey(id, w.namespace, w.name)
              if (w.apiVersion === 'v1' && w.kind === 'Pod' && !map[k]) map[k] = w
            }
          } catch (e) {
            const error = toSparError(e)
            if (haltsPolling(error) || error.code === 'forbidden') halted.current.ids.add(id)
            failure = error
          }
        }),
      )
      if (failure && halted.current.ids.size === ids.length) throw failure
      const json = JSON.stringify(map)
      if (json !== last.current.json) last.current = { json, map }
      return last.current.map
    },
    [transport],
  )
  const { data } = usePolledCall(key, fetch, WARNINGS_POLL_MS)
  return data ?? undefined
}
