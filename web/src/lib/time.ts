const S = 1000
const M = 60 * S
const H = 60 * M
const D = 24 * H
const Y = 365 * D

const UNITS: [number, string][] = [
  [Y, 'y'],
  [D, 'd'],
  [H, 'h'],
  [M, 'm'],
  [S, 's'],
]

/**
 * formatRelative is the time since `then` in its two largest units:
 * `45s`, `5m 3s`, `7d 12h`, `2y 30d`. A time in the future (clock skew)
 * reads `0s`.
 */
export function formatRelative(then: Date, now: Date): string {
  const ms = Math.max(0, now.getTime() - then.getTime())
  if (ms < M) return `${Math.floor(ms / S)}s`
  const i = UNITS.findIndex(([size]) => ms >= size)
  const [big, bigUnit] = UNITS[i]
  const [small, smallUnit] = UNITS[i + 1]
  return `${Math.floor(ms / big)}${bigUnit} ${Math.floor((ms % big) / small)}${smallUnit}`
}

const formatters = new Map<string, Intl.DateTimeFormat>()

function formatter(timeZone: string | undefined): Intl.DateTimeFormat {
  const key = timeZone ?? ''
  let f = formatters.get(key)
  if (!f) {
    f = new Intl.DateTimeFormat('en-GB', {
      timeZone,
      day: 'numeric',
      month: 'short',
      year: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hourCycle: 'h23',
      timeZoneName: 'shortOffset',
    })
    formatters.set(key, f)
  }
  return f
}

/**
 * formatAbsolute renders a time in the local timezone (or `timeZone`) with
 * its offset: "12 Oct 2026, 23:54:35 GMT+5:30".
 */
export function formatAbsolute(t: Date, timeZone?: string): string {
  return formatter(timeZone).format(t)
}

/**
 * formatTimestamp renders an RFC 3339 time as relative plus absolute:
 * "7d 12h ago (12 Oct 2026, 23:54:35 GMT+5:30)". Empty or invalid input
 * reads empty.
 */
export function formatTimestamp(rfc3339: string, now: Date, timeZone?: string): string {
  if (!rfc3339) return ''
  const t = new Date(rfc3339)
  if (Number.isNaN(t.getTime())) return ''
  return `${formatRelative(t, now)} ago (${formatAbsolute(t, timeZone)})`
}
