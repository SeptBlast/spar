// Encoding of the values KeyValueEditor shows and saves.

/** decodeSecret turns a base64 Secret value into text, or null when it is not UTF-8 text. */
export function decodeSecret(b64: string): string | null {
  try {
    const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))
    // ignoreBOM keeps a leading BOM, so saving does not drop it.
    return new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes)
  } catch {
    return null
  }
}

/** encodeSecret base64-encodes UTF-8 text for a Secret's data. */
export function encodeSecret(text: string): string {
  let bin = ''
  for (const b of new TextEncoder().encode(text)) bin += String.fromCharCode(b)
  return btoa(bin)
}

/** isBase64 reports whether s is padded standard base64. */
export function isBase64(s: string): boolean {
  return /^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(s)
}

/** A textarea turns CRLF into LF: restore it for a value that used CRLF. */
export function keepLineEndings(original: string, edited: string): string {
  return original.includes('\r\n') ? edited.replace(/\r?\n/g, '\r\n') : edited
}
