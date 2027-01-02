import { useEffect, useRef } from 'react'
import { create } from 'zustand'
import { useTransport } from '@/app/spar'
import { usePanes } from '@/state/panes'
import { toSparError } from '@/transport/transport'
import type { AIAnswer, AIPreview, AIProvider, AIRequest, ObjectRef, SparEvent } from '@/transport/types'

export interface AIRun {
  status: 'preparing' | 'preview' | 'streaming' | 'done' | 'stopped' | 'error'
  text: string
  answer?: AIAnswer
  error?: string
  /** The request was refused: sending it again cannot succeed. */
  refused?: boolean
  preview?: AIPreview
  /** Of an explain: the field path, "" for the whole document. */
  path?: string
}

export interface AIThreadState {
  run: AIRun | null
  /** Totals of the current run. */
  inputTokens: number
  outputTokens: number
  /** In dollars; null when the provider has no prices. */
  cost: number | null
}

const EMPTY: AIThreadState = { run: null, inputTokens: 0, outputTokens: 0, cost: null }

/** The most finished threads kept for objects to come back to. */
const MAX_FINISHED = 20

/**
 * useAIThreads keeps the threads, by pane and object, least recently used
 * first, and the providers that answered a previewed request, for as long as
 * the app runs. A thread is kept while its run is under way or, up to
 * MAX_FINISHED, once it has ended, until its pane closes.
 */
export const useAIThreads = create<{ threads: Record<string, AIThreadState>; previewed: string[] }>()(() => ({
  threads: {},
  previewed: [],
}))

const ended = (x: AIThreadState) => ['done', 'stopped', 'error'].includes(x.run?.status ?? '')

const keyOf = (paneId: string, ref: ObjectRef) => JSON.stringify([paneId, ref])

/** Stores a thread as the most recently used one, and evicts beyond the cap. */
function keep(threads: Record<string, AIThreadState>, key: string, x: AIThreadState) {
  const next = { ...threads }
  delete next[key]
  next[key] = x
  const finished = Object.keys(next).filter((k) => ended(next[k]))
  for (const k of finished.slice(0, Math.max(0, finished.length - MAX_FINISHED))) delete next[k]
  return next
}

function drop(dropped: (key: string) => boolean) {
  useAIThreads.setState((s) => ({ threads: Object.fromEntries(Object.entries(s.threads).filter(([k]) => !dropped(k))) }))
}

usePanes.subscribe((s, before) => {
  if (s.panes === before.panes) return
  const closed = before.panes.filter((p) => !s.panes.some((q) => q.id === p.id))
  if (closed.length) drop((k) => closed.some((p) => k.startsWith(`[${JSON.stringify(p.id)},`)))
})

let previews = 0

export function costOf(p: AIProvider | undefined, input: number, output: number): number | null {
  if (!p?.priceInPerMTok && !p?.priceOutPerMTok) return null
  return (input * (p.priceInPerMTok ?? 0) + output * (p.priceOutPerMTok ?? 0)) / 1e6
}

/**
 * useAIThread is the AI thread of one object in one pane. Nothing is sent until
 * diagnose or explain is called, and with a preview not until confirm. Unmounting stops a
 * running reply.
 */
export function useAIThread(ref: ObjectRef, paneId: string) {
  const t = useTransport()
  const key = keyOf(paneId, ref)
  const thread = useAIThreads((s) => s.threads[key]) ?? EMPTY
  // Moves on whenever what is running is no longer wanted.
  const seq = useRef(0)
  const live = useRef<(() => void) | null>(null)
  const pending = useRef<{ req: AIRequest; provider?: AIProvider } | null>(null)
  // The token of the preview being gathered.
  const gathering = useRef<string | null>(null)

  // Only diagnose makes a thread: nothing else may bring back a dropped one.
  const update = (fn: (x: AIThreadState) => AIThreadState, create = false) =>
    useAIThreads.setState((s) => {
      const x = s.threads[key] ?? (create ? EMPTY : undefined)
      return x ? { threads: keep(s.threads, key, fn(x)) } : s
    })
  const patch = (run: Partial<AIRun>) => update((x) => (x.run ? { ...x, run: { ...x.run, ...run } } : x))

  const stop = () => {
    seq.current++
    live.current?.()
    live.current = null
    pending.current = null
    // Ends its reads of the cluster.
    if (gathering.current) t.call('CancelAIPreview', gathering.current).catch(() => {})
    gathering.current = null
    update((x) => {
      const status = x.run?.status
      // Nothing was sent yet: there is nothing to keep.
      if (status === 'preview' || (status === 'preparing' && !x.run?.text)) return { ...x, run: null }
      return status === 'streaming' ? { ...x, run: { ...x.run!, status: 'stopped' } } : x
    })
  }

  useEffect(
    () => () => {
      stop()
      // Deselected: only a run that ended is worth coming back to.
      const x = useAIThreads.getState().threads[key]
      if (x && !ended(x)) drop((k) => k === key)
    },
    [], // eslint-disable-line react-hooks/exhaustive-deps
  )

  // A rejected call that is forbidden is the AI policy or RBAC. A provider that
  // refuses a key answers in the session instead, and may be retried.
  const fail = (reason: unknown) => {
    const e = toSparError(reason)
    patch({ status: 'error', error: e.message, refused: e.code === 'forbidden' })
  }

  const start = async (req: AIRequest, provider: AIProvider | undefined) => {
    const mine = ++seq.current
    patch({ status: 'streaming', preview: undefined })
    let id: string | null = null
    // Events may come before StartAI answers with the session's id.
    const early: SparEvent[] = []
    const handle = (ev: SparEvent) => {
      if ((ev.type !== 'session-data' && ev.type !== 'session-closed') || ev.sessionId !== id) return
      if (ev.type === 'session-closed') {
        off()
        live.current = null
        if (ev.error) fail(new Error(ev.error.message))
        else update((x) => (x.run?.status === 'streaming' ? { ...x, run: { ...x.run, status: 'done' } } : x))
        return
      }
      const ai = ev.ai
      if (!ai) return
      // A reply is proof the request was sent: key and provider errors arrive
      // in the session too, and then the next one is previewed again.
      const name = req.provider
      if (req.previewId && name && (ai.kind === 'usage' || (ai.kind === 'text' && ai.text))) {
        useAIThreads.setState((s) => (s.previewed.includes(name) ? s : { previewed: [...s.previewed, name] }))
      }
      if (ai.kind === 'text' && ai.text) {
        update((x) => (x.run ? { ...x, run: { ...x.run, text: x.run.text + ai.text } } : x))
      } else if (ai.kind === 'usage') {
        const input = ai.inputTokens ?? 0
        const output = ai.outputTokens ?? 0
        const cost = costOf(provider, input, output)
        update((x) => ({
          ...x,
          inputTokens: x.inputTokens + input,
          outputTokens: x.outputTokens + output,
          cost: cost === null ? x.cost : (x.cost ?? 0) + cost,
        }))
      } else if (ai.kind === 'answer') {
        patch({ text: ai.text ?? '', answer: ai.answer })
      } else if (ai.kind === 'error') {
        patch({ status: 'error', error: ai.error?.message })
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
      if (seq.current === mine) fail(e)
    }
  }

  const begin = async (feature: 'diagnose' | 'explain', path?: string) => {
    stop()
    const mine = ++seq.current
    update(() => ({ ...EMPTY, run: { status: 'preparing', text: '', path } }), true)
    try {
      const ai = (await t.call('GetSettings')).ai
      const name = ai?.default || ai?.providers[0]?.name
      const provider = ai?.providers.find((p) => p.name === name)
      const req: AIRequest = { feature, object: ref, provider: name, text: path }
      if (seq.current !== mine) return
      const mode = ai?.preview ?? 'first'
      if (name && (mode === 'always' || (mode === 'first' && !useAIThreads.getState().previewed.includes(name)))) {
        const token = `ai-${Date.now().toString(36)}-${++previews}`
        gathering.current = token
        const preview = await t.call('PreviewAI', { ...req, cancelToken: token })
        if (gathering.current === token) gathering.current = null
        if (seq.current !== mine) return
        // Cancel forgets the id, so what was shown is never sent.
        pending.current = { req: { ...req, previewId: preview.previewId }, provider }
        patch({ status: 'preview', preview })
        return
      }
      await start(req, provider)
    } catch (e) {
      if (seq.current === mine) fail(e)
    }
  }

  const confirm = async () => {
    const next = pending.current
    if (!next) return
    pending.current = null
    await start(next.req, next.provider)
  }

  // Cancelling the preview and stopping a reply are the same: drop the run.
  // The conflict view's "Discard mine": the fix was made from an old object.
  const dismissFix = () =>
    update((x) =>
      x.run?.answer
        ? {
            ...x,
            run: { ...x.run, answer: { ...x.run.answer, patchApplies: false, patchBlocked: 'You discarded this fix. Ask again for a new one.' } },
          }
        : x,
    )

  return {
    ...thread,
    dismissFix,
    ref,
    diagnose: () => begin('diagnose'),
    explain: (path: string) => begin('explain', path),
    confirm,
    cancel: stop,
    stop,
  }
}
