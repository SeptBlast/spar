import { useCallback, useEffect, useRef } from 'react'

type DiffModels = { original: { dispose(): void }; modified: { dispose(): void } }

/**
 * @monaco-editor/react disposes the diff models before the widget lets go of
 * them ("TextModel got disposed before DiffEditorWidget model got reset").
 * A DiffEditor that keeps its models on unmount passes the returned function
 * as onMount; they are disposed once the widget itself is gone.
 */
export function useDiffModelDisposal() {
  const models = useRef<DiffModels | null>(null)
  useEffect(
    () => () => {
      const m = models.current
      models.current = null
      if (m) setTimeout(() => (m.original.dispose(), m.modified.dispose()), 0)
    },
    [],
  )
  return useCallback((editor: { getModel(): DiffModels | null }) => {
    models.current = editor.getModel()
  }, [])
}
