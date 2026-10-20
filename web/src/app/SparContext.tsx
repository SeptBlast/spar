import type { ReactNode } from 'react'
import { SparContext, type SparContextValue } from './spar'

/** SparProvider makes the transport and cluster store available to hooks. */
export function SparProvider({ transport, clusters, children }: SparContextValue & { children: ReactNode }) {
  return <SparContext.Provider value={{ transport, clusters }}>{children}</SparContext.Provider>
}
