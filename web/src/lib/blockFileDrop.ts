/**
 * blockFileDrop stops a file dropped on the window from navigating the
 * webview to it. Drags an inner target already accepted, and drags without
 * files (such as the hotbar's reorder), are left alone. Returns an
 * uninstaller.
 */
export function blockFileDrop(doc: Document): () => void {
  const block = (e: DragEvent) => {
    if (e.defaultPrevented || !e.dataTransfer?.types.includes('Files')) return
    e.preventDefault()
    e.dataTransfer.dropEffect = 'none'
  }
  doc.addEventListener('dragover', block)
  doc.addEventListener('drop', block)
  return () => {
    doc.removeEventListener('dragover', block)
    doc.removeEventListener('drop', block)
  }
}
