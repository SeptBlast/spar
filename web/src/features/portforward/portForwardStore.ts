import { create } from 'zustand'
import { toSparError, type Transport } from '@/transport/transport'
import type { PortForward, PortForwardRequest } from '@/transport/types'

interface PortForwardState {
  forwards: PortForward[]
  /** Starts listening to port-forward events and loads the running ones. Returns an unsubscribe. */
  start(t: Transport): () => void
  open(t: Transport, req: PortForwardRequest): Promise<PortForward>
  stop(t: Transport, id: string): Promise<void>
}

const upsert = (list: PortForward[], f: PortForward) =>
  f.state === 'stopped' ? list.filter((x) => x.id !== f.id) : list.some((x) => x.id === f.id) ? list.map((x) => (x.id === f.id ? f : x)) : [...list, f]

/**
 * usePortForwards mirrors the backend's running port forwards (spec §5.3):
 * the list on start, then every state change from port-forward events.
 * Forwards are never restored on launch (ADR 0008).
 */
export const usePortForwards = create<PortForwardState>()((set) => ({
  forwards: [],
  start(t) {
    const off = t.onEvent((ev) => {
      if (ev.type === 'port-forward') set((s) => ({ forwards: upsert(s.forwards, ev.portForward) }))
    })
    void t.call('ListPortForwards').then(
      (list) => set({ forwards: list ?? [] }),
      () => {},
    )
    return off
  },
  async open(t, req) {
    const f = await t.call('StartPortForward', req)
    set((s) => ({ forwards: upsert(s.forwards, f) }))
    return f
  },
  async stop(t, id) {
    try {
      await t.call('StopPortForward', id)
    } catch (e) {
      // Already gone on the backend: drop it here too.
      if (toSparError(e).code !== 'not_found') throw e
    }
    set((s) => ({ forwards: s.forwards.filter((x) => x.id !== id) }))
  },
}))
