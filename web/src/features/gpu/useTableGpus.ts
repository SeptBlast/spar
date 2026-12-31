import { useCallback, useEffect, useMemo, useRef } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { metricsKey, useEachCluster, useTableClusters } from '@/features/resources/usePodMetrics'
import { usePolledCall } from '@/features/resources/usePolledCall'
import { useAppSettings } from '@/features/settings/appSettings'
import { isNodes } from '@/features/shells/kinds'
import { usePane } from '@/state/panes'
import type { RowState } from '@/state/rows'
import { toSparError, type SparError } from '@/transport/transport'
import type { GPUStat } from '@/transport/types'
import { isNvidiaNode } from './nvidia'

export interface TableGpus {
  /**
   * Mean utilisation per node, keyed like the usage; null when no cluster of
   * the table has DCGM, which hides the column.
   */
  util: Record<string, number> | null
  error: SparError | null
  /** The failed cluster's values are those of an earlier read. */
  stale?: boolean
  errorCluster?: string
}

/** Each node's mean over its GPUs; a GPU shared by several pods counts once. */
function nodeMeans(cluster: string, gpus: GPUStat[]): [string, number][] {
  const nodes = new Map<string, Map<string, number>>()
  for (const g of gpus) {
    if (!g.node || g.util == null) continue
    let mine = nodes.get(g.node)
    if (!mine) nodes.set(g.node, (mine = new Map()))
    const gpu = `${g.uuid}/${g.index}/${g.instance ?? ''}`
    mine.set(gpu, Math.max(g.util, mine.get(gpu) ?? 0))
  }
  return [...nodes].map(([node, mine]) => [
    metricsKey(cluster, '', node),
    [...mine.values()].reduce((a, b) => a + b, 0) / mine.size,
  ])
}

/** The clusters of ids that have an NVIDIA node among the rows. */
function withGpus(ids: string[], rows: RowState): string[] {
  const found = new Set<string>()
  for (const row of rows.byKey.values()) if (isNvidiaNode(row)) found.add(row.cluster)
  return ids.filter((id) => found.has(id))
}

/**
 * useTableGpus polls GPUMetrics for a pane's Nodes table, at the metrics poll
 * interval while the table is shown, once per usable cluster that has an
 * NVIDIA node: the others' Prometheus is not asked. A cluster whose read fails
 * keeps its last values and is asked again, unless its credential has expired;
 * they are dropped when it leaves the polled set or its source changes.
 */
export function useTableGpus(paneId: string, rows: RowState): TableGpus {
  const transport = useTransport()
  const pane = usePane(paneId)
  const usable = useTableClusters(paneId)
  const nodes = pane?.view === 'resources' && !!pane.gvr && isNodes(pane.gvr)
  const ids = useMemo(() => (nodes ? withGpus(usable, rows) : []), [nodes, usable, rows])
  // With each cluster's source: its values are not another source's.
  const key = useStore(useClusterStore(), (s) =>
    ids.length > 0 ? JSON.stringify(ids.map((id) => [id, s.clusters.find((c) => c.id === id)?.tags.metrics])) : null,
  )
  const eachCluster = useEachCluster()
  // Each polled cluster's last means, by its part of the key; absent without DCGM.
  const last = useRef(new Map<string, [string, number][]>())
  useEffect(() => {
    const polled = new Set((key ? (JSON.parse(key) as unknown[]) : []).map((c) => JSON.stringify(c)))
    for (const k of last.current.keys()) if (!polled.has(k)) last.current.delete(k)
  }, [key])
  const fetch = useCallback(
    async (key: string) => {
      const sources = new Map((JSON.parse(key) as [string, unknown][]).map((c) => [c[0], JSON.stringify(c)]))
      const ids = [...sources.keys()]
      let transient: { cluster: string; error: SparError } | undefined
      const halted = await eachCluster(key, ids, async (id) => {
        const source = sources.get(id)!
        try {
          const res = await transport.call('GPUMetrics', id, '')
          if (res.dcgm) last.current.set(source, nodeMeans(id, res.gpus ?? []))
          else last.current.delete(source)
        } catch (e) {
          const error = toSparError(e)
          // No Prometheus: the column is hidden, as without DCGM.
          if (error.code === 'not_found') return void last.current.delete(source)
          if (error.code === 'auth_expired') {
            last.current.delete(source)
            throw error
          }
          transient ??= { cluster: id, error }
        }
      })
      const means = ids.map((id) => last.current.get(sources.get(id)!)).filter((m) => m !== undefined)
      const failure = halted ?? transient
      return {
        util: means.length > 0 ? Object.fromEntries(means.flat()) : null,
        failure,
        stale: !!failure && last.current.has(sources.get(failure.cluster)!),
      }
    },
    [transport, eachCluster],
  )
  const pollMs = useAppSettings((s) => s.metricsPollSeconds) * 1000
  const { data, error } = usePolledCall(key, fetch, pollMs)
  if (error) return { util: null, error }
  return {
    util: data?.util ?? null,
    error: data?.failure?.error ?? null,
    errorCluster: data?.failure?.cluster,
    stale: data?.stale,
  }
}
