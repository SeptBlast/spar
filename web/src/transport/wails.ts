import { toSparError, SparError, type Transport } from './transport'
import type { ApiMethods, SparEvent } from './types'

/** The Wails v2 event channel every backend event is pushed on. */
export const EVENT_CHANNEL = 'spar:event'

type Bound = (...args: unknown[]) => Promise<unknown>

/**
 * The parts of `window` the Wails v2 runtime injects. Bindings live at
 * window.go.<go package>.<struct>; the Go package is `wails`, struct `App`.
 */
export interface WailsWindow {
  go?: { wails?: { App?: Record<string, Bound> } }
  runtime?: {
    EventsOn(name: string, cb: (...data: unknown[]) => void): () => void
    BrowserOpenURL?(url: string): void
  }
}

/** True when running inside the Wails webview. */
export function hasWails(win: unknown = globalThis): boolean {
  const w = win as WailsWindow
  return typeof w.go?.wails?.App === 'object' && typeof w.runtime?.EventsOn === 'function'
}

/** createWailsTransport binds the Transport to the injected Wails runtime. */
export function createWailsTransport(win: WailsWindow = globalThis as unknown as WailsWindow): Transport {
  return {
    call(m, ...args) {
      const fn = win.go?.wails?.App?.[m]
      const p: Promise<unknown> =
        typeof fn === 'function'
          ? fn(...args).catch((reason: unknown) => {
              throw toSparError(reason)
            })
          : Promise.reject(new SparError('internal', `backend method ${m} is not bound`))
      return p as ReturnType<ApiMethods[typeof m]>
    },
    onEvent(h) {
      const on = win.runtime?.EventsOn
      if (!on) return () => {}
      return on(EVENT_CHANNEL, (ev) => h(ev as SparEvent))
    },
    openURL(url) {
      win.runtime?.BrowserOpenURL?.(url)
    },
  }
}
