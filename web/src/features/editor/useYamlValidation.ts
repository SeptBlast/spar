import { useEffect, useState } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { toSparError } from '@/transport/transport'
import type { YAMLValidation } from '@/transport/types'

/** How long typing must pause before the YAML is checked. */
export const VALIDATE_DEBOUNCE_MS = 500

/**
 * useYamlValidation checks `text` against the cluster's schema once typing
 * pauses. Pass null while there are no edits: nothing is then asked of the
 * cluster. A failed check reads as
 * "unavailable": validation never stands in the way of saving.
 */
export function useYamlValidation(cluster: string, text: string | null): YAMLValidation | null {
  const transport = useTransport()
  const usable = useClusterUsable(cluster)
  const [result, setResult] = useState<YAMLValidation | null>(null)
  // A report about edits that are gone is not shown for the next ones.
  if (text === null && result !== null) setResult(null)
  useEffect(() => {
    if (text === null || !usable) return
    let live = true
    const timer = setTimeout(() => {
      transport.call('ValidateYAML', cluster, text).then(
        (r) => live && setResult(r),
        (e: unknown) => live && setResult({ available: false, reason: toSparError(e).message, markers: [] }),
      )
    }, VALIDATE_DEBOUNCE_MS)
    return () => {
      live = false
      clearTimeout(timer)
    }
  }, [transport, cluster, text, usable])
  return text === null ? null : result
}
