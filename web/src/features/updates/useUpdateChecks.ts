import { useEffect } from 'react'
import { useTransport } from '@/app/spar'
import { useUpdates } from './updateStore'

const HOUR_MS = 3_600_000
const DAY_MS = 24 * HOUR_MS

/**
 * While the user has opted in, checks for updates on launch and every 24 h,
 * with one timer. A launch within an hour of the previous check (even one
 * before a restart) waits out that hour.
 */
export function useUpdateChecks() {
  const t = useTransport()
  const enabled = useUpdates((s) => s.checkForUpdates)

  useEffect(() => {
    if (!enabled) return
    let timer: ReturnType<typeof setTimeout>
    const tick = () => {
      const { lastCheckedAt, checkedThisRun, check } = useUpdates.getState()
      const gap = checkedThisRun ? DAY_MS : HOUR_MS
      // A time in the future (the clock moved back) does not hold the check.
      const since = lastCheckedAt === undefined ? gap : Date.now() - lastCheckedAt
      if (since >= 0 && since < gap) {
        timer = setTimeout(tick, gap - since)
        return
      }
      check(t)
      timer = setTimeout(tick, DAY_MS)
    }
    tick()
    return () => clearTimeout(timer)
  }, [enabled, t])
}
