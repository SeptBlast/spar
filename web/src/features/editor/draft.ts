import { create } from 'zustand'
import { usePanes, type PanesState } from '@/state/panes'
import type { ObjectRef } from '@/transport/types'

/** A suggested new text for one object's YAML editor. */
export interface EditorDraft {
  ref: ObjectRef
  yaml: string
  /** The version the suggestion was made from. */
  resourceVersion: string
}

/**
 * useEditorDraft carries a suggested change (Security Center) to the object's
 * YAML editor, which loads it as unsaved edits and clears it. Nothing is
 * applied until the user saves.
 */
export const useEditorDraft = create<{
  draft: EditorDraft | null
  set(draft: EditorDraft): void
  clear(): void
}>()((set) => ({
  draft: null,
  set: (draft) => set({ draft }),
  clear: () => set({ draft: null }),
}))

export function sameRef(a: ObjectRef, b: ObjectRef): boolean {
  return (
    a.cluster === b.cluster &&
    a.namespace === b.namespace &&
    a.name === b.name &&
    a.gvr.group === b.gvr.group &&
    a.gvr.resource === b.gvr.resource
  )
}

const selected = (s: PanesState) => s.panes.find((p) => p.id === s.focused)?.selection ?? null

// A draft is for the object being opened: it is dropped once the selection
// moves to another one.
usePanes.subscribe((state, before) => {
  const { draft, clear } = useEditorDraft.getState()
  const now = selected(state)
  if (draft && now !== selected(before) && !(now && sameRef(now, draft.ref))) clear()
})
