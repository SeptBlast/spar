import { useStore } from 'zustand'
import { useClusterStore } from '@/app/spar'
import { isUsable } from './clusterStore'

/** useClusterUsable is isUsable for one cluster, reactive. */
export function useClusterUsable(id: string | null | undefined): boolean {
  return useStore(useClusterStore(), (s) => isUsable(s, id))
}

/** useClustersUsable is true when every listed cluster is usable. */
export function useClustersUsable(ids: readonly string[]): boolean {
  return useStore(useClusterStore(), (s) => ids.length > 0 && ids.every((id) => isUsable(s, id)))
}
