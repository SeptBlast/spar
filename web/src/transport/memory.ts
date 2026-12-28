import { SparError, toSparError, type Transport } from './transport'
import type { ApiMethods, DiagnosticsInfo, SparEvent, UpdateInfo } from './types'

export type MemoryHandlers = { [K in keyof ApiMethods]?: ApiMethods[K] } & {
  SaveTextFile?: Transport['saveTextFile']
  DiagnosticsInfo?: Transport['diagnosticsInfo']
  OpenLogsFolder?: Transport['openLogsFolder']
  AcknowledgeCrash?: Transport['acknowledgeCrash']
  CheckForUpdates?: Transport['checkForUpdates']
}

export interface MemoryTransport extends Transport {
  /** Every call made, as [method, ...args], under the Go method name. */
  calls: unknown[][]
  /** Every URL passed to openURL; nothing is opened. */
  opened: string[]
  /** Push an event to every onEvent handler. */
  emit(ev: SparEvent): void
}

/**
 * An in-process Transport for tests and for running the UI in a plain
 * browser (`npm run dev` outside Wails). Unhandled methods reject with
 * `internal`.
 */
export function createMemoryTransport(handlers: MemoryHandlers = {}): MemoryTransport {
  const listeners = new Set<(e: SparEvent) => void>()
  const calls: unknown[][] = []
  const opened: string[] = []
  const invoke = (m: keyof MemoryHandlers, args: unknown[]): Promise<unknown> => {
    calls.push([m, ...args])
    const fn = handlers[m] as ((...a: unknown[]) => Promise<unknown>) | undefined
    return fn
      ? Promise.resolve()
          .then(() => fn(...args))
          .catch((reason: unknown) => {
            throw toSparError(reason)
          })
      : Promise.reject(new SparError('internal', `${m} is not available in this transport`))
  }
  return {
    calls,
    opened,
    openURL(url) {
      opened.push(url)
    },
    emit(ev) {
      for (const h of [...listeners]) h(ev)
    },
    call(m, ...args) {
      return invoke(m, args) as ReturnType<ApiMethods[typeof m]>
    },
    saveTextFile(name, content) {
      return invoke('SaveTextFile', [name, content]) as Promise<boolean>
    },
    diagnosticsInfo() {
      return invoke('DiagnosticsInfo', []) as Promise<DiagnosticsInfo>
    },
    openLogsFolder() {
      return invoke('OpenLogsFolder', []) as Promise<void>
    },
    acknowledgeCrash() {
      return invoke('AcknowledgeCrash', []) as Promise<void>
    },
    checkForUpdates() {
      return invoke('CheckForUpdates', []) as Promise<UpdateInfo>
    },
    onEvent(h) {
      listeners.add(h)
      return () => listeners.delete(h)
    },
  }
}
