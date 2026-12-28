import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { Dock } from '@/features/dock/Dock'
import type { OpenTarget } from '@/features/dock/dockStore'
import { fakeLayout, renderWithSpar } from '@/test/spar'
import type { LogsRequest } from '@/transport/types'

const TARGET: OpenTarget = {
  cluster: 'c1',
  namespace: 'ml',
  pod: 'web-0',
  container: 'app',
  containers: [{ name: 'app', kind: 'main' }],
}

fakeLayout()

async function openLogs() {
  let n = 0
  const r = await renderWithSpar(<Dock />, { OpenLogs: async () => `s${++n}`, CloseSession: async () => {} })
  await act(async () => {
    await r.dock.getState().openLogs(TARGET)
  })
  const requests = () => r.t.calls.filter((c) => c[0] === 'OpenLogs').map((c) => c[1] as LogsRequest)
  return { ...r, requests }
}

describe('log history', () => {
  it('asks for the last 1000 lines by default', async () => {
    const { requests } = await openLogs()
    expect(requests()[0].tailLines).toBe(1000)
    expect(requests()[0]).not.toHaveProperty('sinceSeconds')
  })

  it('reopens with the chosen tail and age; All sends no limit', async () => {
    const { requests } = await openLogs()
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Tail lines' }), 'All')
    await waitFor(() => expect(requests()).toHaveLength(2))
    expect(requests()[1]).not.toHaveProperty('tailLines')
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Since' }), 'Last hour')
    await waitFor(() => expect(requests()).toHaveLength(3))
    expect(requests()[2].sinceSeconds).toBe(3600)
    expect(requests()[2]).not.toHaveProperty('tailLines')
  })

  it('keeps the choice in a saved layout and defaults an older one', async () => {
    const { dock, requests } = await openLogs()
    await act(async () => {
      await dock.getState().restartLogs(dock.getState().tabs[0].id, { tailLines: 0 })
    })
    const saved = dock.getState().serialize()
    act(() => dock.getState().hydrate(saved))
    await act(async () => {
      await dock.getState().reconnect(saved.tabs[0].id)
    })
    expect(requests().at(-1)).not.toHaveProperty('tailLines')

    const { tailLines: _tail, ...old } = saved.tabs[0]
    act(() => dock.getState().hydrate({ ...saved, tabs: [old] }))
    await act(async () => {
      await dock.getState().reconnect(old.id)
    })
    expect(requests().at(-1)?.tailLines).toBe(1000)
  })
})
