import { useState, type ReactNode } from 'react'
import { createDockStore, type DockStore } from '@/features/dock/dockStore'
import { SparContext, type SparContextValue } from './spar'

type SparProviderProps = Omit<SparContextValue, 'dock'> & {
  /** The dock store; created from the transport and clusters when absent. */
  dock?: DockStore
  children: ReactNode
}

/** SparProvider makes the transport, cluster store and dock store available to hooks. */
export function SparProvider({ transport, clusters, dock, children }: SparProviderProps) {
  const [own] = useState(() => dock ?? createDockStore(transport, clusters))
  return <SparContext.Provider value={{ transport, clusters, dock: dock ?? own }}>{children}</SparContext.Provider>
}
