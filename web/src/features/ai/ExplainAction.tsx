import { useEffect, useRef } from 'react'
import type { monaco } from '@/lib/monaco'
import { yamlPathAt } from './yamlPath'

/**
 * ExplainAction adds Explain to the editor's context menu, for the field the
 * cursor or selection starts on and for the whole document. Only the path is
 * sent: the backend reads the object itself.
 */
export function ExplainAction({
  editor,
  onExplain,
}: {
  editor: monaco.editor.IStandaloneCodeEditor
  onExplain(path: string): void
}) {
  const latest = useRef(onExplain)
  useEffect(() => {
    latest.current = onExplain
  })
  useEffect(() => {
    const field = () => {
      const model = editor.getModel()
      const at = editor.getSelection()?.getStartPosition()
      if (!model || !at) return latest.current('')
      // A click in the indentation, or on "- ", means the field of the line.
      const indent = /^[\s-]*/.exec(model.getLineContent(at.lineNumber))![0].length
      const offset = Math.max(model.getOffsetAt(at), model.getOffsetAt({ lineNumber: at.lineNumber, column: 1 }) + indent)
      latest.current(yamlPathAt(model.getValue(), offset))
    }
    const actions = [
      editor.addAction({ id: 'spar.explain-field', label: 'Explain this field', contextMenuGroupId: 'navigation', contextMenuOrder: 1, run: field }),
      editor.addAction({
        id: 'spar.explain-document',
        label: 'Explain this document',
        contextMenuGroupId: 'navigation',
        contextMenuOrder: 2,
        run: () => latest.current(''),
      }),
    ]
    return () => actions.forEach((a) => a.dispose())
  }, [editor])
  return null
}
