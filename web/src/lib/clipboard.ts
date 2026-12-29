interface WailsClipboard {
  runtime?: { ClipboardSetText?(text: string): Promise<boolean> }
}

/**
 * writeClipboard copies text with the clipboard API, or with the Wails
 * runtime when the webview has no clipboard API. It rejects when neither is
 * available or the copy is refused; some WebKit builds throw synchronously,
 * which rejects too.
 */
export async function writeClipboard(text: string): Promise<void> {
  const clip = typeof navigator !== 'undefined' ? navigator.clipboard : undefined
  if (clip?.writeText) return clip.writeText(text)
  const runtime = (globalThis as unknown as WailsClipboard).runtime
  if (!runtime?.ClipboardSetText) throw new Error('no clipboard')
  if ((await runtime.ClipboardSetText(text)) === false) throw new Error('clipboard refused')
}
