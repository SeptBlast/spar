import { useSyncExternalStore } from 'react'

const S = 1000
const M = 60 * S
const H = 60 * M
const D = 24 * H
const Y = 365 * D

/**
 * formatAge renders the time since `created` kubectl style, in the largest
 * whole unit: `45s`, `12m`, `5h`, `3d`, `2y`. A creation time in the future
 * (clock skew) reads `0s`; an invalid date reads empty.
 */
export function formatAge(created: Date, now: Date): string {
  const t = created.getTime()
  if (Number.isNaN(t)) return ''
  const ms = Math.max(0, now.getTime() - t)
  if (ms < M) return `${Math.floor(ms / S)}s`
  if (ms < H) return `${Math.floor(ms / M)}m`
  if (ms < D) return `${Math.floor(ms / H)}h`
  if (ms < Y) return `${Math.floor(ms / D)}d`
  return `${Math.floor(ms / Y)}y`
}

// One shared 1s clock for every Age cell: the interval runs only while at
// least one component is subscribed.
const listeners = new Set<() => void>()
let timer: ReturnType<typeof setInterval> | undefined
let now = Date.now()

function subscribe(cb: () => void): () => void {
  listeners.add(cb)
  if (timer === undefined) {
    now = Date.now()
    timer = setInterval(() => {
      now = Date.now()
      for (const l of [...listeners]) l()
    }, S)
  }
  return () => {
    listeners.delete(cb)
    if (listeners.size === 0 && timer !== undefined) {
      clearInterval(timer)
      timer = undefined
    }
  }
}

const getNow = () => now

/** useNow returns the shared clock's current time (ms), re-rendering every second. */
export function useNow(): number {
  return useSyncExternalStore(subscribe, getNow, getNow)
}
