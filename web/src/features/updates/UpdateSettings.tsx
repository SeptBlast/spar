import { useEffect, useId, useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { isReleaseURL, useUpdates } from './updateStore'

/** The Settings > General rows for the app version and the update check. */
export function UpdateSettings() {
  const t = useTransport()
  const enabled = useUpdates((s) => s.checkForUpdates)
  const info = useUpdates((s) => s.info)
  const failed = useUpdates((s) => s.failed)
  const checking = useUpdates((s) => s.checking)
  const hintId = useId()
  const [version, setVersion] = useState('…')

  useEffect(() => {
    let cancelled = false
    t.call('Debug').then(
      (d) => {
        if (!cancelled) setVersion(d.version)
      },
      () => {},
    )
    return () => {
      cancelled = true
    }
  }, [t])

  const result = () => {
    if (checking) return 'Checking…'
    if (failed) return 'Could not check for updates.'
    if (!info) return null
    if (!info.newer) return 'Spar is up to date.'
    const text = `New version ${info.latest}`
    return isReleaseURL(info.url) ? (
      <button type="button" className="underline" onClick={() => t.openURL(info.url)}>
        {text}
      </button>
    ) : (
      text
    )
  }

  return (
    <div className="grid justify-items-start gap-1">
      <span className="font-medium">Updates</span>
      <span>
        Version <span className="font-mono">{version}</span>
      </span>
      <label className="inline-flex items-center gap-2">
        <input
          type="checkbox"
          aria-describedby={hintId}
          checked={enabled}
          onChange={(e) => useUpdates.getState().setCheckForUpdates(e.target.checked)}
        />
        Check for updates
      </label>
      <span id={hintId} className="text-muted-foreground">
        Once a day, Spar asks GitHub for the latest release. Nothing else is sent.
      </span>
      <div className="flex items-center gap-2">
        <Button variant="outline" size="sm" disabled={checking} onClick={() => useUpdates.getState().check(t)}>
          Check now
        </Button>
        <span aria-live="polite">{result()}</span>
      </div>
    </div>
  )
}
