import { useCallback } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { usePolledCall, type Polled } from '@/features/resources/usePolledCall'
import { useAppSettings } from '@/features/settings/appSettings'
import type { StorageSummary } from '@/transport/types'

/**
 * useStorageSummary polls StorageSummary for a usable cluster at the
 * metrics poll interval while `enabled` (a view that shows it is open).
 * An unusable cluster is never called (ADR 0008). `once` polls only on
 * mount and refresh, for a single detail view.
 */
export function useStorageSummary(cluster: string | null | undefined, enabled = true, once = false): Polled<StorageSummary> {
  const t = useTransport()
  const usable = useClusterUsable(cluster ?? null)
  const seconds = useAppSettings((s) => s.metricsPollSeconds)
  const fetch = useCallback((id: string) => t.call('StorageSummary', id), [t])
  return usePolledCall<StorageSummary>(enabled && usable && cluster ? cluster : null, fetch, once ? 0 : seconds * 1000)
}
