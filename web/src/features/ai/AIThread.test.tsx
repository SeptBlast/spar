import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { usePanes } from '@/state/panes'
import { renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { MemoryHandlers, MemoryTransport } from '@/transport/memory'
import type { AIEvent, AIRequest, AISettings, ObjectRef, Settings } from '@/transport/types'
import { AIThread } from './AIThread'
import { useAIThread, useAIThreads } from './useAIThread'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const POD: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'pods' }, namespace: 'default', name: 'web' }
const NODE: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'nodes' }, namespace: '', name: 'n1' }

function Harness({ onSelect, paneId = 'pane-1' }: { onSelect?(ref: ObjectRef): void; paneId?: string }) {
  const thread = useAIThread(POD, paneId)
  return <AIThread thread={thread} onDiagnose={() => void thread.diagnose()} onSelect={onSelect ?? (() => {})} />
}

const provider = { name: 'claude', kind: 'anthropic' as const, model: 'm', priceInPerMTok: 3, priceOutPerMTok: 15 }

function handlers(ai: Partial<AISettings> = {}, over: MemoryHandlers = {}): MemoryHandlers {
  let seq = 0
  let previews = 0
  return {
    GetSettings: async () => ({ ai: { providers: [provider], ...ai } }) as Settings,
    PreviewAI: async () => ({ provider: 'claude', local: false, body: '[system]\nthe exact body', tokens: 7, previewId: `v${++previews}` }),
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

beforeEach(() => useAIThreads.setState({ threads: {}, previewed: [] }))

describe('AIThread preview', () => {
  it('sends nothing on mount, and nothing when the preview is cancelled', async () => {
    const { t } = await renderWithSpar(<Harness />, handlers())
    expect(called(t, 'PreviewAI')).toHaveLength(0)

    await press('Diagnose this object')
    const dialog = await screen.findByRole('dialog', { name: 'What will be sent' })
    expect(within(dialog).getByLabelText('Request body')).toHaveTextContent('the exact body')
    expect(dialog).toHaveTextContent('claude')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(called(t, 'StartAI')).toHaveLength(0)
  })

  it('previews only before the first request by default', async () => {
    const { t } = await renderWithSpar(<Harness />, handlers())
    await press('Diagnose this object')
    await press('Send')
    const req = { feature: 'diagnose', object: POD, provider: 'claude' }
    await waitFor(() => expect(called(t, 'StartAI')).toEqual([['StartAI', { ...req, previewId: 'v1' }]]))
    await send(t, 's1', { kind: 'text', text: 'fine' })
    await end(t, 's1')
    await press('Diagnose again')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(2))
    expect(called(t, 'PreviewAI')).toHaveLength(1)
  })

  it.each([
    ['always', 2],
    ['never', 0],
  ] as const)('with preview %s previews %i of two requests', async (preview, previews) => {
    const { t } = await renderWithSpar(<Harness />, handlers({ preview }))
    for (const [i, name] of ['Diagnose this object', 'Diagnose again'].entries()) {
      await press(name)
      if (previews) await press('Send')
      await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(i + 1))
      await end(t, `s${i + 1}`)
    }
    expect(called(t, 'PreviewAI')).toHaveLength(previews)
  })
})

describe('AIThread reply', () => {
  it('streams text, then shows the answer card with links, tokens and cost', async () => {
    const selected: ObjectRef[] = []
    const { t } = await renderWithSpar(<Harness onSelect={(r) => selected.push(r)} />, handlers({ preview: 'never' }))
    await press('Diagnose this object')
    await screen.findByRole('button', { name: 'Stop' })
    await send(t, 's1', { kind: 'text', threadId: 's1' })
    await send(t, 's1', { kind: 'text', text: 'The node is ' })
    await send(t, 'other', { kind: 'text', text: 'not mine' })
    await send(t, 's1', { kind: 'text', text: 'full.\n```json\n{"likely' })
    expect(screen.getByText('The node is full.')).toBeInTheDocument()
    expect(screen.queryByText(/likely|not mine/)).not.toBeInTheDocument()

    await send(t, 's1', { kind: 'usage', inputTokens: 1000, outputTokens: 100 })
    await send(t, 's1', {
      kind: 'answer',
      text: 'The node is full.',
      answer: {
        likelyCause: 'Out of memory',
        evidence: [
          { text: 'has MemoryPressure', object: 'Node n1', ref: NODE },
          { text: 'is odd', object: 'Thing x' },
        ],
        nextSteps: ['Add a node'],
        patch: 'kind: Pod',
      },
    })
    await end(t, 's1')
    const card = screen.getByRole('region', { name: 'Diagnosis' })
    expect(card).toHaveTextContent('Out of memory')
    expect(card).toHaveTextContent('Add a node')
    expect(card).toHaveTextContent('kind: Pod')
    expect(within(card).queryByRole('button', { name: 'Thing x' })).not.toBeInTheDocument()
    await userEvent.click(within(card).getByRole('button', { name: 'Node n1' }))
    expect(selected).toEqual([NODE])
    expect(screen.getByText('1000 tokens in · 100 out · $0.0045')).toBeInTheDocument()
  })

  it('shows the provider error inline and retries', async () => {
    const { t } = await renderWithSpar(<Harness />, handlers({ preview: 'never', providers: [{ name: 'o', kind: 'openaicompat', model: 'm' }] }))
    await press('Diagnose this object')
    await screen.findByRole('button', { name: 'Stop' })
    await send(t, 's1', { kind: 'usage', inputTokens: 5 })
    await send(t, 's1', { kind: 'error', error: { code: 'forbidden', message: 'o: 401 Unauthorized: bad key' } })
    await end(t, 's1')
    expect(screen.getByRole('alert')).toHaveTextContent('o: 401 Unauthorized: bad key')
    expect(screen.getByText('5 tokens in · 0 out')).toBeInTheDocument()
    await press('Retry')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(2))
  })

  it('resets the counters on a new run and offers no Retry for a policy refusal', async () => {
    let refuse = false
    const { t } = await renderWithSpar(
      <Harness />,
      handlers(
        { preview: 'never' },
        {
          StartAI: async () => {
            if (refuse) throw new SparError('forbidden', 'AI is off for this cluster')
            return 's1'
          },
        },
      ),
    )
    await press('Diagnose this object')
    await screen.findByRole('button', { name: 'Stop' })
    await send(t, 's1', { kind: 'usage', inputTokens: 1440, outputTokens: 319 })
    await end(t, 's1')
    expect(screen.getByText(/1440 tokens in/)).toBeInTheDocument()

    refuse = true
    await press('Diagnose again')
    expect(await screen.findByRole('alert')).toHaveTextContent('AI is off for this cluster')
    expect(screen.queryByText(/tokens in/)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
  })

  it('shows a refused start, and an event sent before it returned', async () => {
    let refuse = true
    let transport: MemoryTransport
    const { t } = await renderWithSpar(
      <Harness />,
      handlers(
        { preview: 'never' },
        {
          StartAI: async () => {
            if (refuse) throw new SparError('unreachable', 'the cluster did not answer')
            transport.emit({ type: 'session-data', sessionId: 's9', ai: { kind: 'text', text: 'early' } })
            return 's9'
          },
        },
      ),
    )
    transport = t
    await press('Diagnose this object')
    expect(await screen.findByRole('alert')).toHaveTextContent('the cluster did not answer')
    refuse = false
    await press('Retry')
    expect(await screen.findByText('early')).toBeInTheDocument()
  })

  it('stops on Stop and when the panel goes away', async () => {
    const r = await renderWithSpar(<Harness />, handlers({ preview: 'never' }))
    await press('Diagnose this object')
    await press('Stop')
    await waitFor(() => expect(called(r.t, 'CloseSession')).toEqual([['CloseSession', 's1']]))
    expect(screen.getByText('Stopped.')).toBeInTheDocument()

    await press('Diagnose again')
    await screen.findByRole('button', { name: 'Stop' })
    r.unmount()
    await waitFor(() => expect(called(r.t, 'CloseSession')).toHaveLength(2))
  })
})

describe('AIThread suggested fix', () => {
  it('is dismissed by discarding it in the conflict view', async () => {
    const { t } = await renderWithSpar(
      <Harness />,
      handlers(
        { preview: 'never' },
        {
          Get: async () => ({ ref: POD, yaml: 'a: 1\n', resourceVersion: '5', kind: 'Pod' }),
          Apply: async () => {
            throw new SparError('conflict', 'modified')
          },
        },
      ),
    )
    await press('Diagnose this object')
    await screen.findByRole('button', { name: 'Stop' })
    await send(t, 's1', {
      kind: 'answer',
      answer: { likelyCause: 'c', evidence: [], nextSteps: [], patch: 'a: 2\n', patchApplies: true, resourceVersion: '4' },
    })
    await end(t, 's1')
    await userEvent.click(await screen.findByRole('button', { name: 'Apply' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Discard mine' }))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Apply' })).not.toBeInTheDocument())
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Diagnosis' })).toHaveTextContent('a: 2')
    expect(screen.getByText('You discarded this fix. Ask again for a new one.')).toBeInTheDocument()
  })
})

describe('AIThread preview ids', () => {
  it('never sends a cancelled preview', async () => {
    const { t } = await renderWithSpar(<Harness />, handlers())
    await press('Diagnose this object')
    await press('Cancel')
    await press('Diagnose this object')
    await press('Send')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(1))
    expect(called(t, 'StartAI')[0][1]).toMatchObject({ previewId: 'v2' })
  })

  it('previews again after a start that failed', async () => {
    let fail = true
    const { t } = await renderWithSpar(
      <Harness />,
      handlers(
        {},
        {
          StartAI: async () => {
            if (fail) throw new SparError('conflict', 'The preview expired: review it again')
            return 's1'
          },
        },
      ),
    )
    await press('Diagnose this object')
    await press('Send')
    expect(await screen.findByRole('alert')).toHaveTextContent('The preview expired')
    fail = false
    await press('Retry')
    await press('Send')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(2))
    expect(called(t, 'PreviewAI')).toHaveLength(2)
    expect(called(t, 'StartAI')[1][1]).toMatchObject({ previewId: 'v2' })
  })

  it('previews again when the session failed before any reply', async () => {
    const { t } = await renderWithSpar(<Harness />, handlers())
    await press('Diagnose this object')
    await press('Send')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(1))
    await send(t, 's1', { kind: 'text', threadId: 's1' })
    await send(t, 's1', { kind: 'error', error: { code: 'forbidden', message: 'bad key' } })
    await end(t, 's1')
    await press('Retry')
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    expect(called(t, 'PreviewAI')).toHaveLength(2)
    expect(called(t, 'StartAI')).toHaveLength(1)
  })

  it('counts a reply that reports only usage as sent', async () => {
    const { t } = await renderWithSpar(<Harness />, handlers())
    await press('Diagnose this object')
    await press('Send')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(1))
    await send(t, 's1', { kind: 'usage', inputTokens: 1 })
    await end(t, 's1')
    await press('Diagnose again')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(2))
    expect(called(t, 'PreviewAI')).toHaveLength(1)
  })

  it('closes a session that arrives after Stop', async () => {
    let arrive: (id: string) => void = () => {}
    const { t } = await renderWithSpar(
      <Harness />,
      handlers({ preview: 'never' }, { StartAI: () => new Promise<string>((r) => (arrive = r)) }),
    )
    await press('Diagnose this object')
    await press('Stop')
    expect(called(t, 'CloseSession')).toHaveLength(0)
    await act(async () => arrive('late'))
    await waitFor(() => expect(called(t, 'CloseSession')).toEqual([['CloseSession', 'late']]))
    expect(screen.getByText('Stopped.')).toBeInTheDocument()
  })
})

describe('AIThread in two panes on one object', () => {
  it('keeps their runs apart', async () => {
    function Two({ first }: { first: boolean }) {
      return (
        <>
          {first && (
            <section aria-label="a">
              <Harness paneId="a" />
            </section>
          )}
          <section aria-label="b" key="b">
            <Harness paneId="b" />
          </section>
        </>
      )
    }
    function Toggle() {
      const [first, setFirst] = useState(true)
      return (
        <>
          <button onClick={() => setFirst(false)}>close a</button>
          <Two first={first} />
        </>
      )
    }
    const { t } = await renderWithSpar(<Toggle />, handlers())
    const pane = (name: string) => within(screen.getByRole('region', { name }))
    const click = (name: string, button: string) => userEvent.click(pane(name).getByRole('button', { name: button }))

    await click('a', 'Diagnose this object')
    await press('Send')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(1))
    // The reply proves the preview was sent: pane b needs none.
    await send(t, 's1', { kind: 'text', text: 'from one' })
    await click('b', 'Diagnose this object')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(2))
    await send(t, 's2', { kind: 'text', text: 'from two' })
    expect(pane('a').getByText('from one')).toBeInTheDocument()
    expect(pane('b').getByText('from two')).toBeInTheDocument()

    await press('close a')
    await waitFor(() => expect(called(t, 'CloseSession')).toEqual([['CloseSession', 's1']]))
    await send(t, 's2', { kind: 'text', text: ', still' })
    expect(pane('b').getByText('from two, still')).toBeInTheDocument()
  })

  it('sends from the second pane’s preview', async () => {
    const { t } = await renderWithSpar(
      <>
        <section aria-label="a">
          <Harness paneId="a" />
        </section>
        <section aria-label="b">
          <Harness paneId="b" />
        </section>
      </>,
      handlers({ preview: 'always' }),
    )
    await userEvent.click(within(screen.getByRole('region', { name: 'b' })).getByRole('button', { name: 'Diagnose this object' }))
    expect(await screen.findAllByRole('dialog')).toHaveLength(1)
    await press('Send')
    await waitFor(() => expect(called(t, 'StartAI')).toHaveLength(1))
  })
})

describe('AIThread preview cancellation', () => {
  const tokens = (t: MemoryTransport) => called(t, 'PreviewAI').map((c) => (c[1] as AIRequest).cancelToken)

  it.each(['Stop', 'unmount'] as const)('cancels a preview still gathering on %s', async (how) => {
    const r = await renderWithSpar(<Harness />, handlers({}, { PreviewAI: () => new Promise<never>(() => {}) }))
    await press('Diagnose this object')
    await waitFor(() => expect(called(r.t, 'PreviewAI')).toHaveLength(1))
    expect(called(r.t, 'CancelAIPreview')).toHaveLength(0)
    if (how === 'Stop') await press('Stop')
    else r.unmount()
    const [token] = tokens(r.t)
    expect(token).toBeTruthy()
    await waitFor(() => expect(called(r.t, 'CancelAIPreview')).toEqual([['CancelAIPreview', token]]))
  })

  it('cancels nothing once the preview has arrived', async () => {
    const { t } = await renderWithSpar(<Harness />, handlers())
    await press('Diagnose this object')
    await press('Cancel')
    expect(called(t, 'CancelAIPreview')).toHaveLength(0)
  })
})

describe('AIThread retention', () => {
  const keys = () => Object.keys(useAIThreads.getState().threads)
  const done = { run: { status: 'done' as const, text: 'old' }, inputTokens: 0, outputTokens: 0, cost: null }

  it('keeps nothing of an object that was never diagnosed, or whose preview was cancelled', async () => {
    const first = await renderWithSpar(<Harness />, handlers())
    first.unmount()
    expect(keys()).toEqual([])
    const second = await renderWithSpar(<Harness />, handlers())
    await press('Diagnose this object')
    await press('Cancel')
    second.unmount()
    expect(keys()).toEqual([])
  })

  it('keeps a finished reply when deselected, and drops it with its pane', async () => {
    const r = await renderWithSpar(<Harness />, handlers({ preview: 'never' }))
    await press('Diagnose this object')
    await send(r.t, await waitFor(() => 's1'), { kind: 'text', text: 'kept' })
    await end(r.t, 's1')
    r.unmount()
    expect(keys()).toHaveLength(1)
    act(() => {
      usePanes.getState().split('pane-1', 'h')
      usePanes.getState().closePane('pane-1')
    })
    expect(keys()).toEqual([])
  })

  it('drops a running reply with its pane for good', async () => {
    const r = await renderWithSpar(<Harness />, handlers({ preview: 'never' }))
    await press('Diagnose this object')
    await screen.findByRole('button', { name: 'Stop' })
    act(() => {
      usePanes.getState().split('pane-1', 'h')
      usePanes.getState().closePane('pane-1')
    })
    r.unmount()
    expect(keys()).toEqual([])
    await waitFor(() => expect(called(r.t, 'CloseSession')).toHaveLength(1))
  })

  it('keeps at most 20 finished threads, dropping the least recently used', async () => {
    useAIThreads.setState({ threads: Object.fromEntries(Array.from({ length: 20 }, (_, i) => [`old-${i}`, done])) })
    const r = await renderWithSpar(<Harness />, handlers({ preview: 'never' }))
    await press('Diagnose this object')
    await screen.findByRole('button', { name: 'Stop' })
    await end(r.t, 's1')
    expect(keys()).toHaveLength(20)
    expect(keys()).not.toContain('old-0')
    expect(keys()).toContain('old-1')
    expect(screen.getByRole('button', { name: 'Diagnose again' })).toBeInTheDocument()
  })
})
