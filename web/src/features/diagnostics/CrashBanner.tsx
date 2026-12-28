import { useEffect, useState } from 'react'
import { useTransport } from '@/app/spar'
import { Notice } from '@/components/Notice'
import { Button } from '@/components/ui/button'
import { toSparError } from '@/transport/transport'

/**
 * Says once that Spar crashed last time. Dismissing it or opening the logs
 * folder acknowledges the crash, so it does not come back.
 */
export function CrashBanner() {
  const t = useTransport()
  const [time, setTime] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    t.diagnosticsInfo().then(
      ({ lastCrash }) => {
        if (!cancelled && lastCrash && !lastCrash.seen) setTime(lastCrash.time)
      },
      // Without diagnostics (browser preview) there is nothing to report.
      () => {},
    )
    return () => {
      cancelled = true
    }
  }, [t])

  if (time === null) return null

  // A failed acknowledgement only means the banner returns next launch.
  const acknowledge = () => void t.acknowledgeCrash().catch(() => {})
  const open = () => {
    acknowledge()
    t.openLogsFolder().then(
      () => setTime(null),
      (e: unknown) => setError(toSparError(e).message),
    )
  }

  return (
    <Notice role="alert" className="shrink-0 border-b">
      <div className="min-w-0 flex-1">
        <p className="font-medium">
          Spar quit unexpectedly last time ({new Date(time).toLocaleString()}). The crash report is in the logs folder.
        </p>
        {error && <p className="break-all text-status-error">{error}</p>}
      </div>
      <Button size="xs" variant="outline" onClick={open}>
        Open logs folder
      </Button>
      <Button
        size="xs"
        variant="ghost"
        onClick={() => {
          acknowledge()
          setTime(null)
        }}
      >
        Dismiss
      </Button>
    </Notice>
  )
}
