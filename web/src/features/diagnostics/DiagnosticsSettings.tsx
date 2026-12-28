import { useEffect, useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { toSparError } from '@/transport/transport'

/** The Settings > General row that shows the local log folder. */
export function DiagnosticsSettings({ onError }: { onError(message: string): void }) {
  const t = useTransport()
  const [logDir, setLogDir] = useState('')

  useEffect(() => {
    let cancelled = false
    t.diagnosticsInfo().then(
      (d) => {
        if (!cancelled) setLogDir(d.logDir)
      },
      // The path is only secondary text; the button reports its own failure.
      () => {},
    )
    return () => {
      cancelled = true
    }
  }, [t])

  return (
    <div className="grid justify-items-start gap-1">
      <span className="font-medium">Diagnostics</span>
      <Button variant="outline" size="sm" onClick={() => void t.openLogsFolder().catch((e: unknown) => onError(toSparError(e).message))}>
        Open logs folder
      </Button>
      <span className="break-all font-mono text-muted-foreground">{logDir}</span>
    </div>
  )
}
