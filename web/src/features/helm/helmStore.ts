import { create } from 'zustand'

export interface ReleaseKey {
  cluster: string
  namespace: string
  name: string
}

/** A Helm dialog to show (HelmActionHost). */
export type HelmRequest =
  | { kind: 'upgrade' | 'uninstall'; release: ReleaseKey }
  | { kind: 'rollback'; release: ReleaseKey; revision: number }
  | { kind: 'install'; cluster: string; chart: string; version: string; values: string }

export const useHelm = create<{
  /** Bumped when a Helm action ends: release views load again. */
  version: number
  changed(): void
  /** The release open in each pane. */
  selected: Record<string, ReleaseKey | undefined>
  select(paneId: string, release: ReleaseKey | null): void
  request: (HelmRequest & { seq: number }) | null
  open(request: HelmRequest): void
  close(): void
}>()((set, get) => ({
  version: 0,
  changed: () => set({ version: get().version + 1 }),
  selected: {},
  select: (paneId, release) => set({ selected: { ...get().selected, [paneId]: release ?? undefined } }),
  request: null,
  open: (request) => set({ request: { ...request, seq: (get().request?.seq ?? 0) + 1 } }),
  close: () => set({ request: null }),
}))
