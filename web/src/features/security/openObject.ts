import { usePanes } from '@/state/panes'
import type { ObjectRef } from '@/transport/types'

/** openObject shows ref in the pane's detail panel. */
export function openObject(paneId: string, ref: ObjectRef) {
  const { update, setDetailOpen } = usePanes.getState()
  update(paneId, { cluster: ref.cluster, selection: ref })
  setDetailOpen(true)
}
