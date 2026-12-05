import type { MouseEvent } from 'react'

/**
 * LinkCell is a table cell that opens another view in the same pane
 * (Namespace, Controlled By, Node; spec §6.5). Without `onOpen` it is plain
 * text. A click never selects the row underneath.
 */
export function LinkCell({ text, onOpen }: { text: string; onOpen?: () => void }) {
  if (!text) return null
  if (!onOpen) return <>{text}</>
  const click = (e: MouseEvent) => {
    e.preventDefault()
    e.stopPropagation()
    onOpen()
  }
  return (
    <a href="#" onClick={click} className="truncate text-primary underline-offset-2 hover:underline">
      {text}
    </a>
  )
}
