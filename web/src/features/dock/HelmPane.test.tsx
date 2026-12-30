import { act, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { useStore } from 'zustand'
import { useDockStore } from '@/app/spar'
import { calls, resetHelm } from '@/test/helm'
import { renderWithSpar } from '@/test/spar'
import type { ApiError } from '@/transport/types'
import { HelmPane } from './HelmPane'

beforeEach(resetHelm)

/** The Helm tab of the dock, as Dock shows it. */
function HelmTabs() {
  const tab = useStore(useDockStore(), (s) => s.tabs.find((x) => x.kind === 'helm'))
  return tab ? <HelmPane tab={tab} /> : null
}

async function start() {
  const user = userEvent.setup()
  const r = await renderWithSpar(<HelmTabs />, { CloseSession: async () => {} })
  act(() => {
    r.dock.getState().openHelm({ cluster: 'c1', namespace: 'team-a', name: 'web' }, 's1', 'upgrade web')
  })
  return {
    ...r,
    user,
    say: (...lines: string[]) => act(() => r.t.emit({ type: 'session-data', sessionId: 's1', lines })),
    end: (error?: ApiError) => act(() => r.t.emit({ type: 'session-closed', sessionId: 's1', error })),
    log: () => screen.getByRole('log', { name: 'upgrade web' }),
    outcome: () => screen.getByRole('status'),
  }
}

describe('HelmPane', () => {
  it('shows progress as it arrives, then that the action completed', async () => {
    const { say, end, log, outcome } = await start()
    expect(outcome()).toHaveTextContent('Running…')
    say('upgrading web')
    say('release upgraded', 'done')
    expect([...log().children].map((l) => l.textContent)).toEqual(['upgrading web', 'release upgraded', 'done'])
    end()
    expect(outcome()).toHaveTextContent('Completed')
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
  })

  it('shows the failure, with why nothing was rolled back', async () => {
    const { end, outcome } = await start()
    end({ code: 'internal', message: 'timed out; not rolled back: the cluster is read-only, and the release stays failed' })
    expect(outcome()).toHaveTextContent(
      'Failed: timed out; not rolled back: the cluster is read-only, and the release stays failed',
    )
  })

  it('stops a running action once and reports it cancelled', async () => {
    const { user, t, end, outcome } = await start()
    await user.click(screen.getByRole('button', { name: 'Stop' }))
    expect(calls(t, 'CloseSession')).toEqual([['CloseSession', 's1']])
    expect(outcome()).toHaveTextContent('Stopping…')
    expect(screen.getByRole('button', { name: 'Stop' })).toBeDisabled()
    end()
    expect(outcome()).toHaveTextContent('Cancelled. Check the release history.')
  })

  it('reports completed when Stop came too late', async () => {
    const { user, say, end, outcome } = await start()
    await user.click(screen.getByRole('button', { name: 'Stop' }))
    say('done')
    end()
    expect(outcome()).toHaveTextContent('Completed')
  })

  it.each(['rolling back to revision 1', 'uninstalling the failed release'])(
    'offers Stop rollback while "%s", even after Stop',
    async (line) => {
      const { user, t, say, end, log, outcome } = await start()
      await user.click(screen.getByRole('button', { name: 'Stop' }))
      say(line)
      expect(within(log()).getByText(line)).toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: 'Stop rollback' }))
      expect(calls(t, 'CloseSession')).toEqual([
        ['CloseSession', 's1'],
        ['CloseSession', 's1'],
      ])
      end({ code: 'conflict', message: 'cancelled; undoing it was stopped' })
      expect(outcome()).toHaveTextContent('Failed: cancelled; undoing it was stopped')
      expect(screen.queryByRole('button')).not.toBeInTheDocument()
    },
  )

  it('says the outcome is unknown when the session ends without one', async () => {
    const { say, end, outcome } = await start()
    say('upgrading web')
    end()
    expect(outcome()).toHaveTextContent('Stopped (cluster disconnected or set read-only). Check the release history.')
  })
})
