import { act, fireEvent, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { UpdateInfo } from '@/transport/types'
import { UpdateNotice } from './UpdateNotice'
import { UpdateSettings } from './UpdateSettings'
import { useUpdates } from './updateStore'
import { useUpdateChecks } from './useUpdateChecks'

const HOUR = 3_600_000
const DAY = 24 * HOUR
const NOW = new Date('2026-12-28T00:00:00Z').getTime()

const info = (over: Partial<UpdateInfo> = {}): UpdateInfo => ({
  current: '0.1.0',
  latest: '0.2.0',
  newer: true,
  url: 'https://github.com/SeptBlast/spar/releases/tag/v0.2.0',
  publishedAt: '2026-12-01T00:00:00Z',
  ...over,
})

function Harness({ settings = false }: { settings?: boolean }) {
  useUpdateChecks()
  return (
    <>
      <UpdateNotice />
      {settings && <UpdateSettings />}
    </>
  )
}

async function setup(check: () => Promise<UpdateInfo> = async () => info(), settings = false) {
  const r = await renderWithSpar(<Harness settings={settings} />, {
    CheckForUpdates: check,
    Debug: async () => ({ version: '0.1.0', activeInformers: 0, subscriptions: 0, sessions: 0 }),
  })
  await advance(0)
  return r
}

const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const checks = (calls: unknown[][]) => calls.filter((c) => c[0] === 'CheckForUpdates').length
const enable = (over: Partial<ReturnType<typeof useUpdates.getState>> = {}) =>
  useUpdates.setState({ checkForUpdates: true, ...over })

beforeEach(() => {
  vi.useFakeTimers({ now: NOW })
  useUpdates.setState(useUpdates.getInitialState(), true)
})
afterEach(() => {
  vi.useRealTimers()
})

describe('update checks', () => {
  it('never checks while disabled', async () => {
    const { t } = await setup()
    await advance(3 * DAY)
    expect(checks(t.calls)).toBe(0)
  })

  it('checks on start and then every 24 hours', async () => {
    enable()
    const { t } = await setup()
    expect(checks(t.calls)).toBe(1)
    await advance(DAY - 1)
    expect(checks(t.calls)).toBe(1)
    await advance(1)
    expect(checks(t.calls)).toBe(2)
    await advance(DAY)
    expect(checks(t.calls)).toBe(3)
  })

  it('waits out the hour after a check from before the restart', async () => {
    enable({ lastCheckedAt: NOW - HOUR / 4 })
    const { t } = await setup()
    await advance((3 * HOUR) / 4 - 1)
    expect(checks(t.calls)).toBe(0)
    await advance(1)
    expect(checks(t.calls)).toBe(1)
  })

  it('checks at once when the last check is over an hour old', async () => {
    enable({ lastCheckedAt: NOW - HOUR })
    const { t } = await setup()
    expect(checks(t.calls)).toBe(1)
  })

  it('stops the timer when disabled and does not repeat a check when re-enabled', async () => {
    enable()
    const { t } = await setup()
    act(() => useUpdates.getState().setCheckForUpdates(false))
    await advance(2 * DAY)
    expect(checks(t.calls)).toBe(1)
    act(() => useUpdates.getState().setCheckForUpdates(true))
    await advance(0)
    expect(checks(t.calls)).toBe(2)
    act(() => useUpdates.getState().setCheckForUpdates(false))
    act(() => useUpdates.getState().setCheckForUpdates(true))
    await advance(HOUR)
    expect(checks(t.calls)).toBe(2)
  })

  it('announces a newer release, opens it and remembers the dismissal per version', async () => {
    enable()
    let latest = '0.2.0'
    const { t } = await setup(async () => info({ latest }))
    const notice = screen.getByRole('status')
    expect(notice).toHaveTextContent('Spar 0.2.0 is available')
    expect(notice).toHaveTextContent('Update with: brew upgrade --cask spar')
    fireEvent.click(screen.getByRole('button', { name: 'View release' }))
    expect(t.opened).toEqual([info().url])

    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('status')).toBeNull()
    await advance(DAY)
    expect(screen.queryByRole('status')).toBeNull()

    latest = '0.3.0'
    await advance(DAY)
    expect(screen.getByRole('status')).toHaveTextContent('Spar 0.3.0 is available')
  })

  it('offers no link for a release URL outside github.com', async () => {
    enable()
    const { t } = await setup(async () => info({ url: 'https://github.com.evil.example/x' }))
    expect(screen.getByRole('status')).toHaveTextContent('Spar 0.2.0 is available')
    expect(screen.queryByRole('button', { name: 'View release' })).toBeNull()
    expect(t.opened).toEqual([])
  })

  it('reports a failed check in Settings only', async () => {
    enable()
    await setup(async () => {
      throw new SparError('unreachable', 'rate limited')
    }, true)
    expect(screen.queryByText('Spar 0.2.0 is available')).toBeNull()
    expect(screen.getByText('Could not check for updates.')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Dismiss' })).toBeNull()
  })
})

describe('UpdateSettings', () => {
  it('is off by default, checks on demand and shows the version', async () => {
    const { t } = await setup(async () => info({ newer: false, latest: '' }), true)
    expect(screen.getByRole('checkbox', { name: 'Check for updates' })).not.toBeChecked()
    expect(screen.getByText('Once a day, Spar asks GitHub for the latest release. Nothing else is sent.')).toBeInTheDocument()
    expect(screen.getByText('0.1.0')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Check now' }))
    await advance(0)
    expect(checks(t.calls)).toBe(1)
    expect(screen.getByText('Spar is up to date.')).toBeInTheDocument()
  })

  it('links a newer version from the result', async () => {
    const { t } = await setup(undefined, true)
    fireEvent.click(screen.getByRole('button', { name: 'Check now' }))
    await advance(0)
    fireEvent.click(screen.getByRole('button', { name: 'New version 0.2.0' }))
    expect(t.opened).toEqual([info().url])
  })
})
