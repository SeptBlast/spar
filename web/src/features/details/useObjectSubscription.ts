import { useEffect, useState } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { toSparError, type SparError } from '@/transport/transport'
import type { ObjectDeletedEvent, ObjectEvent, ObjectRef, SparEvent } from '@/transport/types'

type ObjEvent = ObjectEvent | ObjectDeletedEvent

function isObjEvent(e: SparEvent): e is ObjEvent {
  return e.type === 'object' || e.type === 'object-deleted'
}

/** A buffer cap while SubscribeObject is in flight (other panels' events too). */
const MAX_BUFFERED = 1_000

export const LAST_APPLIED = 'kubectl.kubernetes.io/last-applied-configuration'

export function isSecretRef(ref: ObjectRef): boolean {
  return ref.gvr.group === '' && ref.gvr.resource === 'secrets'
}

/**
 * sanitize drops what the UI must never hold for a Secret: its values and
 * the last-applied annotation (kubectl stores the full manifest, values
 * included). The overview only needs metadata and status.
 */
export function sanitize(ref: ObjectRef, obj: Record<string, unknown>): Record<string, unknown> {
  if (!isSecretRef(ref)) return obj
  const { data: _data, stringData: _stringData, ...rest } = obj
  const meta = rest.metadata as Record<string, unknown> | undefined
  const ann = meta?.annotations as Record<string, string> | undefined
  if (meta && ann && LAST_APPLIED in ann) {
    const { [LAST_APPLIED]: _lastApplied, ...keep } = ann
    rest.metadata = { ...meta, annotations: keep }
  }
  return rest
}

/** resourceVersionOf reads metadata.resourceVersion of an object map. */
export function resourceVersionOf(obj: Record<string, unknown> | null): string | null {
  const meta = obj?.metadata as { resourceVersion?: unknown } | undefined
  return typeof meta?.resourceVersion === 'string' ? meta.resourceVersion : null
}

export interface ObjectSubscription {
  /** The live object map (Secret values removed), null until the first event. */
  object: Record<string, unknown> | null
  /** An object-deleted event arrived. */
  deleted: boolean
  error: SparError | null
  loading: boolean
}

const IDLE: ObjectSubscription = { object: null, deleted: false, error: null, loading: false }

/**
 * useObjectSubscription keeps a SubscribeObject subscription on `ref` while
 * it is set, following useSubscription: events are buffered until the id is
 * known (the hub emits the current object before SubscribeObject returns),
 * then filtered by subId; cleanup unsubscribes, including a late resolve.
 */
export function useObjectSubscription(ref: ObjectRef | null): ObjectSubscription {
  const transport = useTransport()
  const usable = useClusterUsable(ref?.cluster)
  const key = ref && usable ? JSON.stringify(ref) : null
  const [current, setCurrent] = useState<{ key: string | null } & ObjectSubscription>({ key: null, ...IDLE })

  useEffect(() => {
    if (key === null) return
    const target = JSON.parse(key) as ObjectRef
    let cancelled = false
    let id: string | null = null
    let buffer: ObjEvent[] = []
    let state: ObjectSubscription = { ...IDLE, loading: true }

    const apply = (e: ObjEvent) => {
      state =
        e.type === 'object'
          ? { object: sanitize(target, e.object), deleted: false, error: null, loading: false }
          : { ...state, deleted: true, loading: false }
    }

    const off = transport.onEvent((e) => {
      if (cancelled || !isObjEvent(e)) return
      if (id === null) {
        buffer.push(e)
        if (buffer.length > MAX_BUFFERED) buffer.shift()
        return
      }
      if (e.subId !== id) return
      apply(e)
      setCurrent({ key, ...state })
    })

    transport.call('SubscribeObject', target).then(
      (subId) => {
        if (cancelled) {
          transport.call('Unsubscribe', subId).catch(() => {})
          return
        }
        id = subId
        for (const e of buffer) if (e.subId === subId) apply(e)
        buffer = []
        setCurrent({ key, ...state })
      },
      (err: unknown) => {
        buffer = []
        if (!cancelled) setCurrent({ key, ...IDLE, error: toSparError(err) })
      },
    )

    return () => {
      cancelled = true
      off()
      if (id !== null) transport.call('Unsubscribe', id).catch(() => {})
    }
  }, [transport, key])

  if (key === null) return IDLE
  if (current.key !== key) return { ...IDLE, loading: true }
  const { key: _k, ...rest } = current
  return rest
}
