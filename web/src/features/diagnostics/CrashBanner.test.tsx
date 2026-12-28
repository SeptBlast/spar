import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import { CrashBanner } from './CrashBanner'

const TIME = '2026-12-27T10:30:00Z'

function handlers(seen: boolean): MemoryHandlers {
  return {
    DiagnosticsInfo: async () => ({ logDir: '/home/u/.spar/logs', lastCrash: { path: '/tmp/c.log', time: TIME, seen } }),
    OpenLogsFolder: async () => {},
    AcknowledgeCrash: async () => {},
  }
}

const names = (calls: unknown[][]) => calls.map((c) => c[0])

describe('CrashBanner', () => {
  it('shows an unseen crash with its local time and acknowledges on dismiss', async () => {
    const { t } = await renderWithSpar(<CrashBanner />, handlers(false))
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent(`Spar quit unexpectedly last time (${new Date(TIME).toLocaleString()}).`)
    expect(banner).toHaveTextContent('The crash report is in the logs folder.')

    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(names(t.calls)).toContain('AcknowledgeCrash')
    expect(names(t.calls)).not.toContain('OpenLogsFolder')
  })

  it('opens the logs folder and acknowledges', async () => {
    const { t } = await renderWithSpar(<CrashBanner />, handlers(false))
    await userEvent.click(await screen.findByRole('button', { name: 'Open logs folder' }))
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(names(t.calls)).toContain('OpenLogsFolder')
    expect(names(t.calls)).toContain('AcknowledgeCrash')
  })

  it('says why the logs folder did not open', async () => {
    await renderWithSpar(<CrashBanner />, {
      ...handlers(false),
      OpenLogsFolder: async () => {
        throw new Error('open log directory: exit status 1')
      },
    })
    await userEvent.click(await screen.findByRole('button', { name: 'Open logs folder' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('exit status 1'))
  })

  it('stays hidden for a crash already seen', async () => {
    const { t } = await renderWithSpar(<CrashBanner />, handlers(true))
    await waitFor(() => expect(names(t.calls)).toContain('DiagnosticsInfo'))
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
