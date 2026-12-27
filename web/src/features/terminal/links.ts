/**
 * webURL filters a link printed by a pod: only http: and https: URLs may be
 * opened. Returns the normalised URL (the one to show and open), else null.
 */
export function webURL(uri: string): string | null {
  // Not URL.parse: the webview on older macOS lacks it.
  try {
    const url = new URL(uri)
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : null
  } catch {
    return null
  }
}
