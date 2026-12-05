import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Dock } from '@/features/dock/Dock'
import type { OpenTarget } from '@/features/dock/dockStore'
import { fakeLayout, renderWithSpar } from '@/test/spar'

const TARGET: OpenTarget = {
  cluster: 'c1',
  namespace: 'ml',
  pod: 'web-0',
  container: 'app',
  containers: [
    { name: 'init-db', kind: 'init' },
    { name: 'proxy', kind: 'sidecar' },
    { name: 'app', kind: 'main' },
  ],
}

fakeLayout()

async function openLogs(lines: string[] = []) {
  let n = 0
  const r = await renderWithSpar(<Dock />, {
    OpenLogs: async () => `s${++n}`,
    CloseSession: async () => {},
  })
  await act(async () => {
    await r.dock.getState().openLogs(TARGET)
  })
  if (lines.length) act(() => r.t.emit({ type: 'session-data', sessionId: 's1', lines }))
  const calls = (m: string) => r.t.calls.filter((c) => c[0] === m)
  return { ...r, calls }
}

const shown = () => screen.queryAllByTestId('log-line').map((el) => el.textContent)

describe('LogsPane', () => {
  afterEach(() => vi.restoreAllMocks())

  it('renders streamed lines', async () => {
    await openLogs(['alpha 1', 'beta 2', 'alpha 3'])
    expect(shown()).toEqual(['alpha 1', 'beta 2', 'alpha 3'])
  })

  it('LogsPane filters by regex', async () => {
    await openLogs(['alpha 1', 'beta 2', 'alpha 3', 'alphabet'])
    await userEvent.click(screen.getByRole('checkbox', { name: 'Regex' }))
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search logs' }), 'alpha \\d')
    expect(shown()).toEqual(['alpha 1', 'alpha 3'])
    // Matches are highlighted as text in <mark>, never as HTML.
    const marks = screen.getAllByText(/^alpha \d$/, { selector: 'mark' })
    expect(marks).toHaveLength(2)
  })

  it('plain search is literal and can show all lines with highlights', async () => {
    await openLogs(['a.c', 'abc', 'xyz'])
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search logs' }), 'a.c')
    expect(shown()).toEqual(['a.c'])
    await userEvent.click(screen.getByRole('checkbox', { name: 'Matching only' }))
    expect(shown()).toEqual(['a.c', 'abc', 'xyz'])
    expect(screen.getAllByText('a.c', { selector: 'mark' })).toHaveLength(1)
  })

  it('shows an inline error for an invalid regex', async () => {
    await openLogs(['alpha'])
    await userEvent.click(screen.getByRole('checkbox', { name: 'Regex' }))
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search logs' }), '(')
    expect(screen.getByRole('alert')).toHaveTextContent(/invalid regex/i)
    expect(shown()).toEqual(['alpha'])
  })

  it('never renders log text as HTML', async () => {
    const { container } = await openLogs(['<img src=x onerror=alert(1)>'])
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search logs' }), 'img')
    expect(container.querySelector('img')).toBeNull()
    expect(shown()).toEqual(['<img src=x onerror=alert(1)>'])
  })

  it('LogsPane shows session-closed error', async () => {
    const { t } = await openLogs()
    act(() =>
      t.emit({
        type: 'session-closed',
        sessionId: 's1',
        error: { code: 'invalid', message: 'container "app" in pod "web-0" is waiting to start: ContainerCreating' },
      }),
    )
    expect(screen.getByRole('alert')).toHaveTextContent('container "app" in pod "web-0" is waiting to start: ContainerCreating')
  })

  it('lists init and sidecar containers and reopens on change', async () => {
    const { calls } = await openLogs(['x'])
    const picker = screen.getByRole('combobox', { name: 'Container' })
    expect([...picker.querySelectorAll('option')].map((o) => o.textContent)).toEqual(['init-db (init)', 'proxy (sidecar)', 'app'])
    await userEvent.selectOptions(picker, 'init-db')
    await waitFor(() => expect(calls('OpenLogs')).toHaveLength(2))
    expect(calls('OpenLogs')[1][1]).toMatchObject({ container: 'init-db' })
    expect(calls('CloseSession')).toEqual([['CloseSession', 's1']])
    // The old stream's lines are cleared.
    expect(shown()).toEqual([])
  })

  it('Previous and Timestamps reopen the stream', async () => {
    const { calls } = await openLogs()
    await userEvent.click(screen.getByRole('checkbox', { name: 'Previous' }))
    await waitFor(() => expect(calls('OpenLogs')).toHaveLength(2))
    expect(calls('OpenLogs')[1][1]).toMatchObject({ previous: true, timestamps: false })
    await userEvent.click(screen.getByRole('checkbox', { name: 'Timestamps' }))
    await waitFor(() => expect(calls('OpenLogs')).toHaveLength(3))
    expect(calls('OpenLogs')[2][1]).toMatchObject({ previous: true, timestamps: true })
  })

  it('wrap toggles line wrapping', async () => {
    await openLogs(['x'])
    const line = screen.getByTestId('log-line')
    expect(line.className).toMatch(/whitespace-pre(?!-wrap)/)
    await userEvent.click(screen.getByRole('checkbox', { name: 'Wrap' }))
    expect(screen.getByTestId('log-line').className).toMatch(/whitespace-pre-wrap/)
  })

  it('scrolling up pauses follow and shows Jump to latest', async () => {
    await openLogs(['a', 'b'])
    const scroller = screen.getByTestId('log-scroller')
    Object.defineProperty(scroller, 'scrollHeight', { configurable: true, value: 5000 })
    scroller.scrollTop = 0
    fireEvent.scroll(scroller)
    expect(screen.getByRole('checkbox', { name: 'Follow' })).not.toBeChecked()
    await userEvent.click(screen.getByRole('button', { name: 'Jump to latest' }))
    expect(screen.getByRole('checkbox', { name: 'Follow' })).toBeChecked()
    expect(screen.queryByRole('button', { name: 'Jump to latest' })).toBeNull()
  })

  it('downloads the buffer as <pod>-<container>.log', async () => {
    await openLogs(['one', 'two'])
    let blob: Blob | undefined
    const createObjectURL = vi.fn((b: Blob) => {
      blob = b
      return 'blob:x'
    })
    const revokeObjectURL = vi.fn()
    Object.assign(URL, { createObjectURL, revokeObjectURL })
    let downloadName = ''
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      downloadName = this.download
    })
    await userEvent.click(screen.getByRole('button', { name: 'Download' }))
    expect(click).toHaveBeenCalled()
    expect(downloadName).toBe('web-0-app.log')
    expect(await blob!.text()).toBe('one\ntwo\n')
  })
})
