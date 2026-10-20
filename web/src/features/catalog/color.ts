/**
 * Stable per-cluster colours (spec §6.3). A cluster ID hashes to an OKLCH
 * hue; lightness and chroma are fixed per theme (the `--cluster-l` and
 * `--cluster-c` tokens in styles.css) so that every hue is in the sRGB gamut
 * and passes WCAG AA (4.5:1) against the rail and sidebar backgrounds in
 * both themes. color.test.ts checks all 360 hues against the theme tokens.
 */

/** Lightness/chroma per theme. Must match --cluster-l/--cluster-c. */
export const CLUSTER_LC = {
  light: { l: 0.5, c: 0.08 },
  dark: { l: 0.72, c: 0.1 },
} as const

/** FNV-1a over UTF-16 code units, then a murmur3 finaliser to spread close IDs. */
function hash32(s: string): number {
  let h = 0x811c9dc5
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i)
    h = Math.imul(h, 0x01000193)
  }
  h ^= h >>> 16
  h = Math.imul(h, 0x85ebca6b)
  h ^= h >>> 13
  h = Math.imul(h, 0xc2b2ae35)
  h ^= h >>> 16
  return h >>> 0
}

/** The OKLCH hue (integer degrees) for a cluster ID. */
export function clusterHue(id: string): number {
  return hash32(id) % 360
}

/**
 * clusterColor returns the CSS colour for a cluster: `override` (the
 * cluster's `tags.color`) when set, else an oklch() of the theme's fixed
 * lightness/chroma and the ID's hue.
 */
export function clusterColor(id: string, override?: string): string {
  const o = override?.trim()
  if (o) return o
  return `oklch(var(--cluster-l) var(--cluster-c) ${clusterHue(id)})`
}

// ---- Colour maths for the contrast check -----------------------------------

/** OKLCH → linear sRGB → gamma-encoded sRGB, channels nominally in [0, 1]. */
export function oklchToSrgb(l: number, c: number, hDeg: number): [number, number, number] {
  const h = (hDeg * Math.PI) / 180
  const a = c * Math.cos(h)
  const b = c * Math.sin(h)
  const l_ = (l + 0.3963377774 * a + 0.2158037573 * b) ** 3
  const m_ = (l - 0.1055613458 * a - 0.0638541728 * b) ** 3
  const s_ = (l - 0.0894841775 * a - 1.291485548 * b) ** 3
  const lin = [
    4.0767416621 * l_ - 3.3077115913 * m_ + 0.2309699292 * s_,
    -1.2684380046 * l_ + 2.6097574011 * m_ - 0.3413193965 * s_,
    -0.0041960863 * l_ - 0.7034186147 * m_ + 1.707614701 * s_,
  ]
  const enc = (x: number) => (x <= 0.0031308 ? 12.92 * x : 1.055 * Math.sign(x) * Math.abs(x) ** (1 / 2.4) - 0.055)
  return [enc(lin[0]), enc(lin[1]), enc(lin[2])]
}

function luminance([r, g, b]: [number, number, number]): number {
  const dec = (x: number) => {
    const v = Math.min(1, Math.max(0, x))
    return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
  }
  return 0.2126 * dec(r) + 0.7152 * dec(g) + 0.0722 * dec(b)
}

/** WCAG 2 contrast ratio between two sRGB colours. */
export function contrastRatio(a: [number, number, number], b: [number, number, number]): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}
