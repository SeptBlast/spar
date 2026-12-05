import { createContext, useContext } from 'react'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import type { DockStore } from '@/features/dock/dockStore'
import type { Transport } from '@/transport/transport'

export interface SparContextValue {
  transport: Transport
  clusters: ClusterStore
  dock: DockStore
}

export const SparContext = createContext<SparContextValue | null>(null)

function useSpar(): SparContextValue {
  const v = useContext(SparContext)
  if (!v) throw new Error('SparProvider is missing')
  return v
}

/** useTransport returns the backend transport from SparProvider. */
export function useTransport(): Transport {
  return useSpar().transport
}

/** useClusterStore returns the cluster store from SparProvider. */
export function useClusterStore(): ClusterStore {
  return useSpar().clusters
}

/** useDockStore returns the bottom dock store from SparProvider. */
export function useDockStore(): DockStore {
  return useSpar().dock
}
