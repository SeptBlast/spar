import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { Dock } from '@/features/dock/Dock'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'

const term = vi.hoisted(() => ({
  written: [] as string[],
  onData: null as ((d: string) => void) | null,
  activate: null as ((uri: string) => void) | null,
}))

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    cols = 80
    rows = 24
    options: Record<string, unknown> = {}
    constructor(o?: { linkHandler?: { activate(e: MouseEvent, uri: string): void } }) {
      const h = o?.linkHandler
      term.activate = h ? (uri) => h.activate(new MouseEvent('mouseup'), uri) : null
    }
    loadAddon() {}
    open() {}
    write(s: string, cb?: () => void) {
      term.written.push(s)
      cb?.()
    }
    reset() {}
    onData(cb: (d: string) => void) {
      term.onData = cb
      return { dispose() {} }
    }
    dispose() {}
  },
}))
vi.mock('@xterm/addon-fit', () => ({ FitAddon: class { fit() {} } }))
vi.mock('@xterm/xterm/css/xterm.css', () => ({}))

fakeLayout()

const TARGET = { cluster: 'c1', namespace: 'ml', pod: 'web-0', container: 'app', containers: [{ name: 'app', kind: 'main' as const }] }

describe('TerminalPane', () => {
  it('replays output, sends input and the size, reports the end', async () => {
    const r = await renderWithSpar(<Dock />, { OpenExec: async () => 'x1', CloseSession: async () => {} })
    await act(async () => {
      await r.dock.getState().openExec(TARGET)
    })
    act(() => r.t.emit({ type: 'session-data', sessionId: 'x1', data: 'early$ ' }))
    await waitFor(() => expect(term.onData).not.toBeNull())
    expect(term.written.join('')).toContain('early$ ')
    expect(r.t.calls).toContainEqual(['SessionResize', 'x1', 80, 24])

    act(() => r.t.emit({ type: 'session-data', sessionId: 'x1', data: 'top\r\n' }))
    expect(term.written.at(-1)).toBe('top\r\n')
    act(() => term.onData!('ls\r'))
    expect(r.t.calls).toContainEqual(['SessionInput', 'x1', 'ls\r'])

    act(() => r.t.emit({ type: 'session-closed', sessionId: 'x1', error: { code: 'internal', message: 'exit 137' } }))
    expect(term.written.at(-1)).toContain('[session ended: exit 137]')
  })

  it('opens a link printed by the pod only after the user confirms the full URL', async () => {
    term.activate = null
    const r = await renderWithSpar(<Dock />, { OpenExec: async () => 'x1', CloseSession: async () => {} })
    await act(async () => {
      await r.dock.getState().openExec(TARGET)
    })
    await waitFor(() => expect(term.activate).not.toBeNull())
    const url = 'https://example.com/login?next=%2Fadmin'

    act(() => term.activate!('file:///etc/passwd'))
    expect(screen.queryByRole('dialog')).toBeNull()

    act(() => term.activate!(url))
    expect(screen.getByRole('dialog')).toHaveTextContent(url)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(r.t.opened).toEqual([])

    act(() => term.activate!(url))
    fireEvent.click(screen.getByRole('button', { name: 'Open in browser' }))
    expect(r.t.opened).toEqual([url])
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('refuses a shell on a read-only cluster without calling the backend', async () => {
    const ro = clusterInfo('c1')
    const r = await renderWithSpar(<Dock />, {
      ListClusters: async () => [{ ...ro, tags: { ...ro.tags, readOnly: true } }],
      OpenExec: async () => 'x1',
    })
    await act(async () => {
      await r.dock.getState().openExec(TARGET)
    })
    expect(r.t.calls.some((c) => c[0] === 'OpenExec')).toBe(false)
  })
})
