import { act, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { isMac } from '@/features/catalog/keyboard'
import { FONT_SCALE_MAX, useTheme } from '@/features/theme/theme'
import { useIntents } from '@/state/intents'
import { initialPanesState, usePanes } from '@/state/panes'
import { useVisibleRows } from '@/state/visibleRows'
import type { Row } from '@/transport/types'
import { useKeymap } from './useKeymap'

const PODS = { group: '', version: 'v1', resource: 'pods' }

function row(name: string): Row {
  return {
    key: `c1/ml/${name}`,
    uid: name,
    cluster: 'c1',
    namespace: 'ml',
    name,
    resourceVersion: '1',
    cells: [],
    status: 'ok',
    createdAt: '',
    labels: {},
  }
}

function Harness(props: { onPalette(): void; onDebug(): void }) {
  useKeymap(props)
  return (
    <div data-region="workspace">
      <div data-pane-id="pane-1">
        <input aria-label="Search" />
      </div>
    </div>
  )
}

const selected = () => usePanes.getState().panes[0].selection?.name ?? null

beforeEach(() => {
  usePanes.setState(initialPanesState())
  usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS })
  useVisibleRows.setState({ byPane: { 'pane-1': [row('a'), row('b'), row('c')] } })
  useIntents.setState({ intent: null })
})

function setup() {
  const onPalette = vi.fn()
  const onDebug = vi.fn()
  render(<Harness onPalette={onPalette} onDebug={onDebug} />)
  return { onPalette, onDebug }
}

describe('useKeymap', () => {
  it('j and k move the selection; enter opens details; esc closes', async () => {
    setup()
    act(() => usePanes.getState().setDetailOpen(false))
    await userEvent.keyboard('j')
    expect(selected()).toBe('a')
    await userEvent.keyboard('jj')
    expect(selected()).toBe('c')
    await userEvent.keyboard('j')
    expect(selected()).toBe('c')
    await userEvent.keyboard('k')
    expect(selected()).toBe('b')
    await userEvent.keyboard('{Enter}')
    expect(usePanes.getState().detailOpen).toBe(true)
    await userEvent.keyboard('{Escape}')
    expect(selected()).toBeNull()
  })

  it('action keys send intents for the selection', async () => {
    setup()
    await userEvent.keyboard('j')
    for (const [key, action] of [
      ['e', 'edit'],
      ['l', 'logs'],
      ['s', 'shell'],
      ['{Control>}d{/Control}', 'delete'],
    ] as const) {
      await userEvent.keyboard(key)
      expect(useIntents.getState().intent).toMatchObject({ paneId: 'pane-1', action })
    }
  })

  it('useKeymap ignores keys inside inputs', async () => {
    setup()
    const search = screen.getByRole('textbox', { name: 'Search' })
    await userEvent.click(search)
    await userEvent.keyboard('jel')
    expect(selected()).toBeNull()
    expect(useIntents.getState().intent).toBeNull()
    expect(search).toHaveValue('jel')
  })

  it("/ focuses the focused pane's search, not the first one", async () => {
    render(
      <div data-region="workspace">
        <div data-pane-id="pane-1">
          <input aria-label="Search" />
        </div>
        <div data-pane-id="pane-2">
          <input aria-label="Search" />
        </div>
      </div>,
    )
    setup()
    usePanes.getState().split('pane-1', 'h')
    const focused = usePanes.getState().focused
    const second = document.querySelectorAll('[data-pane-id="pane-2"] input')[0] as HTMLElement
    second.parentElement!.dataset.paneId = focused
    await userEvent.keyboard('/')
    expect(second).toHaveFocus()
  })

  it('/ focuses search; ⌘K and ⌘⇧D open the palette and debug panel, even from an input', async () => {
    const { onPalette, onDebug } = setup()
    await userEvent.keyboard('/')
    const search = screen.getByRole('textbox', { name: 'Search' })
    expect(search).toHaveFocus()
    expect(search).toHaveValue('')
    fireEvent.keyDown(search, { key: 'k', code: 'KeyK', metaKey: true, ctrlKey: true })
    expect(onPalette).not.toHaveBeenCalled() // both modifiers: not the chord
    fireEvent.keyDown(search, { key: 'k', code: 'KeyK', ctrlKey: true })
    fireEvent.keyDown(search, { key: 'k', code: 'KeyK', metaKey: true })
    expect(onPalette).toHaveBeenCalledOnce()
    fireEvent.keyDown(document.body, { key: 'D', code: 'KeyD', metaKey: true, shiftKey: true })
    fireEvent.keyDown(document.body, { key: 'D', code: 'KeyD', ctrlKey: true, shiftKey: true })
    expect(onDebug).toHaveBeenCalledOnce()
  })

  it('⌘= / ⌘- / ⌘0 change the text size within bounds', () => {
    setup()
    const mod = isMac ? { metaKey: true } : { ctrlKey: true }
    const key = (code: string) => fireEvent.keyDown(document.body, { code, ...mod })
    useTheme.getState().setFontScale(1)
    key('Equal')
    expect(useTheme.getState().fontScale).toBe(1.1)
    for (let i = 0; i < 10; i++) key('Equal')
    expect(useTheme.getState().fontScale).toBe(FONT_SCALE_MAX)
    key('Minus')
    expect(useTheme.getState().fontScale).toBe(1.4)
    key('Digit0')
    expect(useTheme.getState().fontScale).toBe(1)
  })

  it('⌘W and ⌘\\ leave panes alone while typing (no lost edits)', () => {
    setup()
    const mod = isMac ? { metaKey: true } : { ctrlKey: true }
    act(() => usePanes.getState().split('pane-1', 'h'))
    expect(usePanes.getState().panes).toHaveLength(2)
    const search = screen.getByRole('textbox', { name: 'Search' })
    fireEvent.keyDown(search, { code: 'KeyW', ...mod })
    expect(usePanes.getState().panes).toHaveLength(2)
    fireEvent.keyDown(search, { code: 'Backslash', ...mod })
    expect(usePanes.getState().panes).toHaveLength(2)
    // Outside an editable target they work.
    fireEvent.keyDown(document.body, { code: 'KeyW', ...mod })
    expect(usePanes.getState().panes).toHaveLength(1)
  })
})
