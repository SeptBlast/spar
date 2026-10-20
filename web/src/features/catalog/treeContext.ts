import { createContext, useContext } from 'react'

/**
 * TreeFocus lets content nested in the catalog tree (the per-cluster
 * navigation tree, spec §6.4) join the catalog's single WAI-ARIA tree: one
 * roving tab stop, and ↑/↓/Home/End across every visible treeitem. Nested
 * items register under a unique `data-key`, take tabIndex 0 only when they
 * are the tab stop, and report focus with setActive.
 */
export interface TreeFocus {
  tabStop: string | null
  setActive(key: string): void
  register(key: string): (el: HTMLLIElement | null) => void
}

const noop = () => {}

/** Outside a catalog tree, nested items are reachable by pointer only. */
export const TreeFocusContext = createContext<TreeFocus>({
  tabStop: null,
  setActive: noop,
  register: () => noop,
})

export function useTreeFocus(): TreeFocus {
  return useContext(TreeFocusContext)
}

/** parentTreeItem is the treeitem that owns `el`'s group, if any. */
export function parentTreeItem(el: HTMLElement): HTMLElement | null {
  return el.parentElement?.closest<HTMLElement>('[role="treeitem"]') ?? null
}

/** firstChildTreeItem is the first treeitem in `el`'s own group, if any. */
export function firstChildTreeItem(el: HTMLElement): HTMLElement | null {
  return el.querySelector<HTMLElement>(':scope > [role="group"] > [role="treeitem"]')
}
