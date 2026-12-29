/** A stable colour per log source, from its "pod/container" name (FNV-1a). */
export function sourceColor(source: string): string {
  let h = 2166136261
  for (let i = 0; i < source.length; i++) h = Math.imul(h ^ source.charCodeAt(i), 16777619)
  // Mid lightness reads on both themes.
  return `hsl(${(h >>> 0) % 360} 65% 48%)`
}
