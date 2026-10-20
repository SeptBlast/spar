import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { SparError } from '@/transport/transport'
import { createMemoryTransport, type MemoryHandlers } from '@/transport/memory'
import type { ClusterInfo } from '@/transport/types'
import { ClusterTree } from './ClusterTree'

function info(id: string): ClusterInfo {
  return {
    id,
    name: id,
    server: `https://${id}.example:6443`,
    defaultNamespace: 'default',
    file: '/k/config',
    source: '/k/config',
    provider: 'generic',
    state: 'disconnected',
    tags: { production: false, readOnly: false },
  }
}

async function setup(hotbar: string[], handlers: MemoryHandlers = {}) {
  const t = createMemoryTransport({
    ListClusters: async () => [info('alpha'), info('beta'), info('gamma')],
    ConnectCluster: async () => {},
    GetHotbar: async () => hotbar,
    SetHotbar: async () => {},
    ...handlers,
  })
  const store = createClusterStore(t)
  await act(async () => {
    await store.getState().start()
  })
  render(<ClusterTree store={store} />)
  const bar = () => screen.getByRole('toolbar', { name: 'Hotbar' })
  const slots = () => within(bar()).getAllByRole('button').map((b) => b.dataset.cluster)
  return { t, store, bar, slots }
}

const setCalls = (t: { calls: unknown[][] }) => t.calls.filter((c) => c[0] === 'SetHotbar')

describe('Hotbar', () => {
  it('shows pinned clusters in order and hides ones that no longer exist', async () => {
    const { slots } = await setup(['gamma', 'gone', 'alpha'])
    expect(slots()).toEqual(['gamma', 'alpha'])
  })

  it('Hotbar reorder persists via SetHotbar', async () => {
    const { t, store, bar, slots } = await setup(['alpha', 'gone', 'beta', 'gamma'])
    const slot = (id: string) => within(bar()).getByTestId(`hotbar-${id}`)

    // Drag gamma onto alpha: gamma moves to the front.
    fireEvent.dragStart(slot('gamma'))
    fireEvent.dragOver(slot('alpha'))
    await act(async () => {
      fireEvent.drop(slot('alpha'))
    })
    expect(slots()).toEqual(['gamma', 'alpha', 'beta'])
    // Hidden entries are kept in the persisted list.
    expect(setCalls(t).at(-1)).toEqual(['SetHotbar', ['gamma', 'alpha', 'beta', 'gone']])
    expect(store.getState().hotbar).toEqual(['gamma', 'alpha', 'beta', 'gone'])

    // Keyboard reorder: Alt+→ moves the focused slot right.
    slot('gamma').focus()
    await act(async () => {
      fireEvent.keyDown(slot('gamma'), { key: 'ArrowRight', altKey: true })
    })
    expect(slots()).toEqual(['alpha', 'gamma', 'beta'])
    expect(setCalls(t).at(-1)).toEqual(['SetHotbar', ['alpha', 'gamma', 'beta', 'gone']])
  })

  it('rolls the order back when SetHotbar fails', async () => {
    const { store, bar, slots } = await setup(['alpha', 'beta'], {
      SetHotbar: async () => {
        throw new SparError('internal', 'disk full')
      },
    })
    const slot = (id: string) => within(bar()).getByTestId(`hotbar-${id}`)
    fireEvent.dragStart(slot('beta'))
    await act(async () => {
      fireEvent.drop(slot('alpha'))
    })
    expect(slots()).toEqual(['alpha', 'beta'])
    expect(store.getState().hotbarError?.message).toBe('disk full')
  })

  it('⌘⇧N focuses hotbar slot N', async () => {
    const { t, store } = await setup(['gamma', 'gone', 'beta'])
    await act(async () => {
      fireEvent.keyDown(window, { code: 'Digit2', key: '@', metaKey: true, shiftKey: true })
    })
    expect(t.calls).toContainEqual(['ConnectCluster', 'beta'])
    expect(store.getState().focusedCluster).toBe('beta')
    // No slot 3: nothing happens; plain ⌘2 is not ours.
    await act(async () => {
      fireEvent.keyDown(window, { code: 'Digit3', key: '#', metaKey: true, shiftKey: true })
      fireEvent.keyDown(window, { code: 'Digit1', key: '1', metaKey: true })
    })
    expect(store.getState().focusedCluster).toBe('beta')
  })

  it('pins and unpins from the tree row', async () => {
    const user = userEvent.setup()
    const { t, slots } = await setup(['alpha'])
    await user.click(screen.getByRole('button', { name: 'Pin beta to hotbar' }))
    expect(slots()).toEqual(['alpha', 'beta'])
    expect(setCalls(t).at(-1)).toEqual(['SetHotbar', ['alpha', 'beta']])
    await user.click(screen.getByRole('button', { name: 'Unpin alpha from hotbar' }))
    expect(slots()).toEqual(['beta'])
    expect(setCalls(t).at(-1)).toEqual(['SetHotbar', ['beta']])
  })
})
