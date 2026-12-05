import { describe, expect, it } from 'vitest'
import { formatAbsolute, formatRelative, formatTimestamp } from './time'

describe('time', () => {
  const created = new Date('2026-10-12T18:24:35Z')

  it('formats relative time in two units', () => {
    const at = (ms: number) => formatRelative(created, new Date(created.getTime() + ms))
    expect(at(45_000)).toBe('45s')
    expect(at(5 * 60_000 + 3_000)).toBe('5m 3s')
    expect(at(3 * 3_600_000 + 5 * 60_000)).toBe('3h 5m')
    expect(at(7 * 86_400_000 + 12 * 3_600_000 + 59_000)).toBe('7d 12h')
    expect(at(2 * 365 * 86_400_000 + 30 * 86_400_000)).toBe('2y 30d')
    expect(at(-5_000)).toBe('0s')
  })

  it('formats absolute time with the timezone offset', () => {
    expect(formatAbsolute(created, 'Asia/Kolkata')).toBe('12 Oct 2026, 23:54:35 GMT+5:30')
    expect(formatAbsolute(created, 'UTC')).toBe('12 Oct 2026, 18:24:35 GMT+0')
  })

  it('combines both', () => {
    const now = new Date(created.getTime() + 7 * 86_400_000 + 12 * 3_600_000)
    expect(formatTimestamp('2026-10-12T18:24:35Z', now, 'Asia/Kolkata')).toBe('7d 12h ago (12 Oct 2026, 23:54:35 GMT+5:30)')
    expect(formatTimestamp('', now)).toBe('')
    expect(formatTimestamp('not a date', now)).toBe('')
  })
})
