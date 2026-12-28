import {
  ERROR_CODES,
  type ApiMethods,
  type DiagnosticsInfo,
  type ErrorCode,
  type SparEvent,
  type UpdateInfo,
} from './types'

/**
 * Transport is how the UI reaches the backend. Desktop mode uses the Wails
 * bindings (wails.ts); Phase 5 adds a WebSocket transport behind the same
 * interface.
 */
export interface Transport {
  call<K extends keyof ApiMethods>(m: K, ...args: Parameters<ApiMethods[K]>): ReturnType<ApiMethods[K]>
  onEvent(h: (e: SparEvent) => void): () => void
  /** Open a URL in the user's browser. Callers filter the scheme first. */
  openURL(url: string): void
  /**
   * Ask the user where to save a text file and write it. `name` is the
   * suggested file name. Resolves false when the user cancels.
   */
  saveTextFile(name: string, content: string): Promise<boolean>
  diagnosticsInfo(): Promise<DiagnosticsInfo>
  /** Show the log folder in the file manager. */
  openLogsFolder(): Promise<void>
  /** Mark the last crash as seen. */
  acknowledgeCrash(): Promise<void>
  /** One request to GitHub; rejects `unreachable` on network or rate limit. */
  checkForUpdates(): Promise<UpdateInfo>
}

/** An apierr.Error decoded on the UI side. */
export class SparError extends Error {
  code: ErrorCode

  constructor(code: ErrorCode, message: string) {
    super(message)
    this.name = 'SparError'
    this.code = code
  }
}

/**
 * isCancelled reports that the user declined the backend's native
 * confirmation dialog: nothing happened and there is nothing to report.
 */
export function isCancelled(reason: unknown): boolean {
  const e = toSparError(reason)
  return e.code === 'forbidden' && e.message === 'cancelled by user'
}

function isErrorCode(v: unknown): v is ErrorCode {
  return typeof v === 'string' && (ERROR_CODES as readonly string[]).includes(v)
}

/**
 * toSparError decodes whatever a backend call rejected with. The backend
 * rejects with the JSON text of an apierr.Error; anything else (a plain
 * string, an Error, a malformed payload) becomes code `internal`.
 */
export function toSparError(reason: unknown): SparError {
  if (reason instanceof SparError) return reason
  const text =
    typeof reason === 'string'
      ? reason
      : reason instanceof Error
        ? reason.message
        : String(reason)
  try {
    const parsed: unknown = JSON.parse(text)
    if (parsed && typeof parsed === 'object') {
      const { code, message } = parsed as { code?: unknown; message?: unknown }
      if (isErrorCode(code)) {
        return new SparError(code, typeof message === 'string' ? message : '')
      }
    }
  } catch {
    // not JSON: fall through
  }
  return new SparError('internal', text)
}
