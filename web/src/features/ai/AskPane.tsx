import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { usePanes } from '@/state/panes'
import { toSparError } from '@/transport/transport'
import type { AIPreview, AIProvider, AIRequest, AITool, SparEvent } from '@/transport/types'
import { PreviewDialog } from './PreviewDialog'
import { costOf, useAIThreads } from './useAIThread'

type Entry = { question: string } | { text: string } | { tool: AITool }
type Status = 'idle' | 'preparing' | 'preview' | 'streaming' | 'stopped' | 'error'

/** Adds a piece of the reply: text grows the last text, a result fills its call. */
function add(entries: Entry[], piece: { text: string } | { tool: AITool }): Entry[] {
  const last = entries[entries.length - 1]
  if ('text' in piece) {
    return last && 'text' in last ? [...entries.slice(0, -1), { text: last.text + piece.text }] : [...entries, piece]
  }
  const i = entries.findLastIndex((e) => 'tool' in e && e.tool.id === piece.tool.id)
  return i < 0 ? [...entries, piece] : entries.map((e, j) => (j === i && 'tool' in e ? { tool: { ...e.tool, ...piece.tool } } : e))
}

/**
 * AskPane asks the AI about the clusters in scope, by default those of the
 * layout. The model reads them with read-only tools, each call shown here.
 * Nothing is sent until Send; closing it stops a running reply.
 */
export function AskPane({ onClose }: { onClose(): void }) {
  const t = useTransport()
  const clusterStore = useClusterStore()
  const clusters = useStore(clusterStore, (s) => s.clusters).filter((c) => c.state === 'ready')
  const [picked, setPicked] = useState(() => {
    const focused = clusterStore.getState().focusedCluster
    return usePanes.getState().panes.flatMap((p) => p.compareClusters ?? [p.cluster || focused || ''])
  })
  const scope = clusters.map((c) => c.id).filter((id) => picked.includes(id))
  const [question, setQuestion] = useState('')
  const [entries, setEntries] = useState<Entry[]>([])
  const [status, setStatus] = useState<Status>('idle')
  const [error, setError] = useState('')
  const [preview, setPreview] = useState<AIPreview>()
  const [provider, setProvider] = useState<AIProvider>()
  const [usage, setUsage] = useState({ input: 0, output: 0, cost: null as number | null })
  const threadId = useRef<string>(undefined)
  // Moves on whenever what is running is no longer wanted.
  const seq = useRef(0)
  const live = useRef<(() => void) | null>(null)
  const pending = useRef<{ req: AIRequest; provider?: AIProvider } | null>(null)

  const settings = () =>
    t.call('GetSettings').then(({ ai }) => {
      const name = ai?.default || ai?.providers[0]?.name
      const p = ai?.providers.find((x) => x.name === name)
      setProvider(p)
      return { ai, name, provider: p }
    })

  const halt = () => {
    seq.current++
    live.current?.()
    live.current = null
    pending.current = null
  }

  useEffect(() => {
    settings().catch(() => {}) // Send reports it
    return halt
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  const fail = (asked: string, message: string) => {
    setStatus('error')
    setError(message)
    setQuestion(asked)
  }

  const start = async (req: AIRequest, p: AIProvider | undefined) => {
    const mine = ++seq.current
    const asked = req.text ?? ''
    setPreview(undefined)
    setStatus('streaming')
    setEntries((x) => [...x, { question: asked }])
    setQuestion('')
    let id: string | null = null
    let thread: string | undefined
    let failed = false
    // Events may come before StartAI answers with the session's id.
    const early: SparEvent[] = []
    const handle = (ev: SparEvent) => {
      if (seq.current !== mine) return
      if ((ev.type !== 'session-data' && ev.type !== 'session-closed') || ev.sessionId !== id) return
      if (ev.type === 'session-closed') {
        off()
        live.current = null
        if (ev.error) fail(asked, ev.error.message)
        else if (!failed) {
          threadId.current = thread
          setStatus('idle')
        }
        return
      }
      const ai = ev.ai
      if (!ai) return
      thread = ai.threadId ?? thread
      // A reply is proof the request was sent.
      const name = req.provider
      if (req.previewId && name && ai.kind !== 'error' && !ai.threadId) {
        useAIThreads.setState((s) => (s.previewed.includes(name) ? s : { previewed: [...s.previewed, name] }))
      }
      if (ai.kind === 'text' && ai.text) {
        const text = ai.text
        setEntries((x) => add(x, { text }))
      } else if ((ai.kind === 'tool-call' || ai.kind === 'tool-result') && ai.tool) {
        const tool = ai.tool
        setEntries((x) => add(x, { tool }))
      } else if (ai.kind === 'usage') {
        const input = ai.inputTokens ?? 0
        const output = ai.outputTokens ?? 0
        const cost = costOf(p, input, output)
        setUsage((u) => ({
          input: u.input + input,
          output: u.output + output,
          cost: cost === null ? u.cost : (u.cost ?? 0) + cost,
        }))
      } else if (ai.kind === 'error') {
        failed = true
        fail(asked, ai.error?.message ?? 'the request failed')
      }
    }
    const off = t.onEvent((ev) => {
      if (id === null) early.push(ev)
      else handle(ev)
    })
    const close = (session: string) => {
      off()
      t.call('CloseSession', session).catch(() => {}) // already gone is fine
    }
    try {
      const session = await t.call('StartAI', req)
      if (seq.current !== mine) return close(session)
      id = session
      live.current = () => close(session)
      early.splice(0).forEach(handle)
    } catch (e) {
      off()
      if (seq.current !== mine) return
      setEntries((x) => x.slice(0, -1))
      fail(asked, toSparError(e).message)
    }
  }

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const mine = ++seq.current
    setStatus('preparing')
    setError('')
    try {
      const { ai, name, provider: p } = await settings()
      if (seq.current !== mine) return
      const req: AIRequest = { feature: 'ask', provider: name, clusters: scope, text: question, threadId: threadId.current }
      const mode = ai?.preview ?? 'first'
      if (name && (mode === 'always' || (mode === 'first' && !useAIThreads.getState().previewed.includes(name)))) {
        const shown = await t.call('PreviewAI', req)
        if (seq.current !== mine) return
        pending.current = { req: { ...req, previewId: shown.previewId }, provider: p }
        setPreview(shown)
        setStatus('preview')
        return
      }
      await start(req, p)
    } catch (err) {
      if (seq.current === mine) fail(question, toSparError(err).message)
    }
  }

  const stop = () => {
    halt()
    setStatus('stopped')
  }

  const reset = () => {
    halt()
    threadId.current = undefined
    setEntries([])
    setError('')
    setUsage({ input: 0, output: 0, cost: null })
    setStatus('idle')
  }

  const busy = status === 'preparing' || status === 'streaming'
  const noTools = provider && !provider.toolUse

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>Ask</DialogTitle>
          <DialogDescription>
            Your AI provider reads the chosen clusters with read-only tools. Nothing is sent until you press Send.
          </DialogDescription>
        </DialogHeader>
        <fieldset className="flex flex-wrap gap-3 text-xs" disabled={busy}>
          <legend className="sr-only">Clusters in scope</legend>
          {clusters.map((c) => (
            <label key={c.id} className="flex items-center gap-1">
              <input
                type="checkbox"
                checked={picked.includes(c.id)}
                onChange={(e) => setPicked((x) => (e.target.checked ? [...x, c.id] : x.filter((id) => id !== c.id)))}
              />
              {c.name}
            </label>
          ))}
        </fieldset>
        <div role="log" aria-label="Conversation" className="max-h-[50vh] space-y-2 overflow-auto text-xs">
          {entries.map((entry, i) =>
            'question' in entry ? (
              <p key={i} className="font-semibold whitespace-pre-wrap">
                {entry.question}
              </p>
            ) : 'text' in entry ? (
              <p key={i} className="whitespace-pre-wrap">
                {entry.text}
              </p>
            ) : (
              <details key={i} className="rounded border p-2">
                <summary className={entry.tool.isError ? 'text-status-error' : 'text-muted-foreground'}>
                  {entry.tool.name} {entry.tool.args}
                  {entry.tool.isError && ' — failed'}
                </summary>
                <pre tabIndex={0} className="mt-1 max-h-60 overflow-auto whitespace-pre-wrap">
                  {entry.tool.result ?? 'Running…'}
                </pre>
              </details>
            ),
          )}
        </div>
        {busy && <p role="status">Waiting for the reply…</p>}
        {status === 'stopped' && <p role="status">Stopped.</p>}
        {noTools && (
          <p role="alert" className="text-status-error">
            This provider can&apos;t use tools
          </p>
        )}
        {status === 'error' && (
          <p role="alert" className="text-status-error">
            {error}
          </p>
        )}
        <form className="flex gap-2" onSubmit={(e) => void submit(e)}>
          <Input
            aria-label="Question"
            placeholder="Why is the api deployment not ready?"
            value={question}
            onChange={(e) => setQuestion(e.target.value)}
          />
          {busy ? (
            <Button key="stop" type="button" variant="outline" onClick={stop}>
              Stop
            </Button>
          ) : (
            <Button key="send" type="submit" disabled={!question.trim() || !scope.length || noTools || status === 'preview'}>
              Send
            </Button>
          )}
        </form>
        <div className="flex items-center gap-2 text-xs">
          {entries.length > 0 && !busy && (
            <Button variant="outline" size="xs" onClick={reset}>
              New thread
            </Button>
          )}
          {(usage.input > 0 || usage.output > 0) && (
            <span className="text-muted-foreground">
              {usage.input} tokens in · {usage.output} out{usage.cost !== null && ` · $${usage.cost.toFixed(4)}`}
            </span>
          )}
        </div>
        {status === 'preview' && preview && (
          <PreviewDialog
            preview={preview}
            onSend={() => {
              const next = pending.current
              pending.current = null
              if (next) void start(next.req, next.provider)
            }}
            onCancel={() => {
              halt()
              setStatus('idle')
            }}
          />
        )}
      </DialogContent>
    </Dialog>
  )
}
