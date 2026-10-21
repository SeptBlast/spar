import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { useSummaryCache } from '@/features/overview/summaryCache'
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

  it('a slot tooltip shows GPU totals per family from the last ClusterSummary only', async () => {
    const gpuRow = { vendor: 'nvidia', family: 'Hopper', product: '', mig: false, unit: 'gpu', nodes: 2, gpus: 16, allocatable: 16, requested: 0, free: 16, notReady: 0, cordoned: 0 }
    const { t, store } = await setup(['alpha', 'beta'])
    act(() => store.setState({ clusters: [{ ...info('alpha'), state: 'ready' }, info('beta'), info('gamma')], liveClusters: ['alpha'] }))
    act(() => useSummaryCache.getState().set('alpha', { totals: [], gpus: [gpuRow] }, new Date(2026, 9, 21, 9, 5)))
    expect(screen.getByTestId('hotbar-alpha').getAttribute('title')).toContain('\nGPUs: Hopper 16 (as of 09:05)\n')
    expect(screen.getByTestId('hotbar-beta').getAttribute('title')).not.toContain('GPUs:')
    expect(t.calls.some((c) => c[0] === 'ClusterSummary')).toBe(false)
    useSummaryCache.setState({ byCluster: {} })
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

  it('⌥⌘N focuses hotbar slot N; ⌘⇧N (macOS screenshots) is not ours', async () => {
    const { t, store } = await setup(['gamma', 'gone', 'beta'])
    await act(async () => {
      fireEvent.keyDown(window, { code: 'Digit2', key: '™', metaKey: true, altKey: true })
    })
    expect(t.calls).toContainEqual(['ConnectCluster', 'beta'])
    expect(store.getState().focusedCluster).toBe('beta')
    // No slot 3; ⌘⇧1 and plain ⌘1 are not hotbar chords.
    await act(async () => {
      fireEvent.keyDown(window, { code: 'Digit3', key: '£', metaKey: true, altKey: true })
      fireEvent.keyDown(window, { code: 'Digit1', key: '!', metaKey: true, shiftKey: true })
      fireEvent.keyDown(window, { code: 'Digit1', key: '1', metaKey: true })
    })
    expect(store.getState().focusedCluster).toBe('beta')
    expect(t.calls.filter((c) => c[0] === 'ConnectCluster')).toHaveLength(1)
  })

  it('ignores the chord in editable targets and while a dialog is open', async () => {
    const { t } = await setup(['alpha'])
    const chord = { code: 'Digit1', key: '¡', metaKey: true, altKey: true }
    const input = document.createElement('input')
    const area = document.createElement('textarea')
    const editable = document.createElement('div')
    editable.setAttribute('contenteditable', 'true') // jsdom lacks the contentEditable setter
    const monaco = document.createElement('div')
    monaco.className = 'monaco-editor'
    const monacoInner = document.createElement('span')
    monaco.append(monacoInner)
    const xterm = document.createElement('div')
    xterm.className = 'xterm'
    document.body.append(input, area, editable, monaco, xterm)
    for (const el of [input, area, editable, monacoInner, xterm]) {
      await act(async () => {
        fireEvent.keyDown(el, chord)
      })
    }
    const dialog = document.createElement('div')
    dialog.setAttribute('role', 'dialog')
    document.body.append(dialog)
    await act(async () => {
      fireEvent.keyDown(window, chord)
    })
    expect(t.calls.some((c) => c[0] === 'ConnectCluster')).toBe(false)
    dialog.remove()
    await act(async () => {
      fireEvent.keyDown(window, chord)
    })
    expect(t.calls).toContainEqual(['ConnectCluster', 'alpha'])
    for (const el of [input, area, editable, monaco, xterm]) el.remove()
  })

  it('is a toolbar with one tab stop and ←/→/Home/End roving focus', async () => {
    const { bar } = await setup(['alpha', 'beta', 'gamma'])
    const slot = (id: string) => within(bar()).getByTestId(`hotbar-${id}`)
    expect(slot('alpha')).toHaveAttribute('tabindex', '0')
    expect(slot('beta')).toHaveAttribute('tabindex', '-1')
    slot('alpha').focus()
    fireEvent.keyDown(slot('alpha'), { key: 'ArrowRight' })
    expect(slot('beta')).toHaveFocus()
    expect(slot('beta')).toHaveAttribute('tabindex', '0')
    expect(slot('alpha')).toHaveAttribute('tabindex', '-1')
    fireEvent.keyDown(slot('beta'), { key: 'End' })
    expect(slot('gamma')).toHaveFocus()
    fireEvent.keyDown(slot('gamma'), { key: 'ArrowRight' })
    expect(slot('gamma')).toHaveFocus()
    fireEvent.keyDown(slot('gamma'), { key: 'Home' })
    expect(slot('alpha')).toHaveFocus()
    fireEvent.keyDown(slot('alpha'), { key: 'ArrowLeft' })
    expect(slot('alpha')).toHaveFocus()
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
