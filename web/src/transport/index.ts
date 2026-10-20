import { createMemoryTransport } from './memory'
import type { Transport } from './transport'
import { createWailsTransport, hasWails } from './wails'

export type { Transport } from './transport'
export { SparError, toSparError } from './transport'

/**
 * defaultTransport picks the Wails bindings inside the desktop webview and
 * an empty in-memory transport otherwise (plain-browser `npm run dev`).
 */
export function defaultTransport(): { transport: Transport; desktop: boolean } {
  if (hasWails()) return { transport: createWailsTransport(), desktop: true }
  return {
    transport: createMemoryTransport({ ListClusters: async () => [], GetHotbar: async () => [] }),
    desktop: false,
  }
}
