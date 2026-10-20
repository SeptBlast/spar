import { act, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Row } from '@/transport/types'
import { rowWarning, WarningCell } from './WarningCell'

const base: Row = {
  key: 'c1/u',
  uid: 'u',
  cluster: 'c1',
  namespace: 'ns',
  name: 'p',
  resourceVersion: '1',
  cells: [],
  status: 'warn',
  createdAt: '2026-10-20T00:00:00Z',
  labels: {},
}
const T0 = Date.parse('2026-10-20T12:00:00Z')

afterEach(() => vi.useRealTimers())

describe('rowWarning', () => {
  it('not ready only after five minutes, judged against now', () => {
    const r = { ...base, notReadySince: '2026-10-20T12:00:00Z' }
    expect(rowWarning(r, T0 + 4 * 60_000)).toBe('')
    expect(rowWarning(r, T0 + 6 * 60_000)).toBe('Not ready for 6m')
    expect(rowWarning(r, T0 + 2 * 3600_000)).toBe('Not ready for 2h')
  })

  it('an error wait reason beats not ready; not ready beats the other server reasons', () => {
    const crash = {
      ...base,
      warning: 'CrashLoopBackOff: container app',
      notReadySince: '2026-10-20T11:00:00Z',
      containers: [{ name: 'app', init: false, state: 'waiting' as const, ready: false, reason: 'CrashLoopBackOff', exitCode: 0, restarts: 3 }],
    }
    expect(rowWarning(crash, T0)).toBe('CrashLoopBackOff: container app')
    const oom = { ...base, warning: 'OOMKilled: container app (last termination)', notReadySince: '2026-10-20T11:00:00Z' }
    expect(rowWarning(oom, T0)).toBe('Not ready for 1h')
    expect(rowWarning({ ...oom, notReadySince: undefined }, T0)).toBe('OOMKilled: container app (last termination)')
  })
})

describe('WarningCell', () => {
  it('shows ⚠ once the shared clock passes five minutes, with no new row event', () => {
    vi.useFakeTimers({ now: T0 + 4 * 60_000 + 58_000 })
    render(<WarningCell row={{ ...base, notReadySince: '2026-10-20T12:00:00Z' }} />)
    expect(screen.queryByRole('img')).toBeNull()
    act(() => vi.advanceTimersByTime(3000))
    expect(screen.getByRole('img', { name: 'Warning: Not ready for 5m' })).toBeInTheDocument()
  })
})
