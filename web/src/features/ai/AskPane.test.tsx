import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { MemoryHandlers, MemoryTransport } from '@/transport/memory'
import type { AIEvent, AIRequest, AISettings, Settings } from '@/transport/types'
import { AskPane } from './AskPane'
import { useAIThreads } from './useAIThread'

const provider = { name: 'claude', kind: 'anthropic' as const, model: 'm', toolUse: true, priceInPerMTok: 3 }

function handlers(ai: Partial<AISettings> = {}, over: MemoryHandlers = {}): MemoryHandlers {
  let seq = 0
  return {
    ListClusters: async () => [clusterInfo('c1'), clusterInfo('c2'), clusterInfo('off', { state: 'disconnected' })],
    GetSettings: async () => ({ ai: { providers: [provider], preview: 'never', ...ai } }) as Settings,
    PreviewAI: async () => ({ provider: 'claude', local: false, body: '[system]\nthe exact body', tokens: 7, previewId: 'v1' }),
    StartAI: async () => `s${++seq}`,
    CloseSession: async () => {},
    CancelAIPreview: async () => {},
    ...over,
  }
}

const send = (t: MemoryTransport, sessionId: string, ai: AIEvent) => act(() => t.emit({ type: 'session-data', sessionId, ai }))
const end = (t: MemoryTransport, sessionId: string) => act(() => t.emit({ type: 'session-closed', sessionId }))
const called = (t: MemoryTransport, method: string) => t.calls.filter((c) => c[0] === method)
const press = (name: string) => userEvent.click(screen.getByRole('button', { name }))
const ask = async (text: string) => {
  await userEvent.type(screen.getByRole('textbox', { name: 'Question' }), text)
  await press('Send')
}

async function open(h: MemoryHandlers = handlers()) {
  const r = await renderWithSpar(<AskPane onClose={() => {}} />, h)
  await screen.findByRole('checkbox', { name: 'c1' })
  return r
}

beforeEach(() => useAIThreads.setState({ threads: {}, previewed: [] }))

describe('AskPane', () => {
  it('is scoped to the clusters of the layout, editable, and sends nothing on open', async () => {
    const { t } = await open()
    expect(screen.getByRole('checkbox', { name: 'c1' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'c2' })).not.toBeChecked()
    expect(screen.queryByRole('checkbox', { name: 'off' })).not.toBeInTheDocument()
    expect(called(t, 'StartAI')).toHaveLength(0)
    await userEvent.click(screen.getByRole('checkbox', { name: 'c2' }))
    await ask('why?')
    expect(called(t, 'StartAI')[0][1]).toMatchObject({ feature: 'ask', clusters: ['c1', 'c2'], text: 'why?' })
  })

  it('sends only the ticked clusters', async () => {
    const { t } = await open()
    await userEvent.click(screen.getByRole('checkbox', { name: 'c2' }))
    await userEvent.click(screen.getByRole('checkbox', { name: 'c1' }))
    await ask('why?')
    expect((called(t, 'StartAI')[0][1] as AIRequest).clusters).toEqual(['c2'])
  })

  it('shows each tool call with its result collapsed, and continues the thread', async () => {
    const { t } = await open()
    await ask('why?')
    send(t, 's1', { kind: 'text', threadId: 'th' })
    send(t, 's1', { kind: 'text', text: 'Looking.' })
    send(t, 's1', { kind: 'tool-call', tool: { id: '1', name: 'get_logs', args: '{"name":"web"}' } })
    send(t, 's1', { kind: 'tool-result', tool: { id: '1', name: 'get_logs', result: 'log line one' } })
    send(t, 's1', { kind: 'tool-call', tool: { id: '2', name: 'get_resource', args: '{}' } })
    send(t, 's1', { kind: 'tool-result', tool: { id: '2', name: 'get_resource', result: 'AI is off', isError: true } })
    send(t, 's1', { kind: 'usage', inputTokens: 1_000_000, outputTokens: 5 })
    send(t, 's1', { kind: 'text', text: 'It crashed.' })
    end(t, 's1')

    const log = screen.getByRole('log')
    const logs = within(log).getByText(/get_logs/).closest('details')!
    expect(logs).not.toHaveAttribute('open')
    expect(logs).toHaveTextContent('log line one')
    expect(within(log).getByText(/get_resource.*failed/)).toBeInTheDocument()
    expect(log.textContent).toMatch(/why\?.*Looking\..*get_logs.*get_resource.*It crashed\./s)
    expect(screen.getByText(/1000000 tokens in · 5 out · \$3\.0000/)).toBeInTheDocument()

    await ask('and then?')
    expect(called(t, 'StartAI')[1][1]).toMatchObject({ threadId: 'th', text: 'and then?' })
  })

  it('cancels with Stop', async () => {
    const { t } = await open()
    await ask('why?')
    send(t, 's1', { kind: 'tool-call', tool: { id: '1', name: 'get_logs', args: '{}' } })
    await press('Stop')
    expect(called(t, 'CloseSession')).toEqual([['CloseSession', 's1']])
    expect(screen.getByRole('status')).toHaveTextContent('Stopped.')
    send(t, 's1', { kind: 'text', text: 'late' })
    expect(screen.queryByText('late')).not.toBeInTheDocument()
  })

  it('previews the first request, and Cancel sends nothing', async () => {
    const { t } = await open(handlers({ preview: 'first' }))
    await ask('why?')
    const dialog = await screen.findByRole('dialog', { name: 'What will be sent' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(called(t, 'StartAI')).toHaveLength(0)
    expect(screen.getByRole('textbox', { name: 'Question' })).toHaveValue('why?')

    await press('Send')
    const again = await screen.findByRole('dialog', { name: 'What will be sent' })
    await userEvent.click(within(again).getByRole('button', { name: 'Send' }))
    expect((called(t, 'StartAI')[0][1] as AIRequest).previewId).toBe('v1')
  })

  it('shows errors, keeps the question, and starts a new thread', async () => {
    let fail = true
    const { t } = await open(
      handlers({}, {
        StartAI: async () => {
          if (fail) throw new SparError('forbidden', 'AI is off for cluster c1')
          return 's1'
        },
      }),
    )
    await ask('why?')
    expect(await screen.findByRole('alert')).toHaveTextContent('AI is off for cluster c1')
    expect(screen.getByRole('textbox', { name: 'Question' })).toHaveValue('why?')

    fail = false
    await press('Send')
    send(t, 's1', { kind: 'error', error: { code: 'unreachable', message: '429 Too Many Requests' } })
    end(t, 's1')
    expect(screen.getByRole('alert')).toHaveTextContent('429')
    await press('New thread')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it("says when the provider can't use tools", async () => {
    await open(handlers({ providers: [{ ...provider, toolUse: false }] }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent("This provider can't use tools"))
    await userEvent.type(screen.getByRole('textbox', { name: 'Question' }), 'why?')
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled()
  })

  it('stops a running reply when closed', async () => {
    const { t, unmount } = await open()
    await ask('why?')
    unmount()
    await waitFor(() => expect(called(t, 'CloseSession')).toHaveLength(1))
  })
})
