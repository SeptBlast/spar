import { useSyncExternalStore } from 'react'

function subscribe(cb: () => void) {
  const mo = new MutationObserver(cb)
  mo.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
  return () => mo.disconnect()
}

/** useEditorTheme follows the app theme (the `dark` class on <html>). */
export function useEditorTheme(): 'vs' | 'vs-dark' {
  return useSyncExternalStore(subscribe, () =>
    document.documentElement.classList.contains('dark') ? 'vs-dark' : 'vs',
  )
}
