import type { Accelerator } from '@/transport/types'

/** An OKLCH colour as [lightness, chroma, hue]. */
export type Oklch = readonly [number, number, number]

/** A colour per theme. styles.css declares each as a `--<prefix>-<name>` token in `:root` and `.dark`. */
export interface ThemeColor {
  light: Oklch
  dark: Oklch
}

/**
 * Vendor tints of the accelerator icon (spec §6.1), as `--accel-<vendor>`.
 * Every tint is in sRGB and passes WCAG AA (4.5:1) against the table row
 * backgrounds (plain, hover/selected accent, card) in both themes;
 * familyTokens.test.ts checks this against styles.css. Hues are Spar's own
 * choice, not vendor brand colours.
 */
export const VENDOR_TINTS: Record<string, ThemeColor> = {
  nvidia: { light: [0.5, 0.13, 140], dark: [0.74, 0.14, 140] },
  amd: { light: [0.5, 0.13, 27], dark: [0.72, 0.13, 27] },
  intel: { light: [0.5, 0.13, 250], dark: [0.72, 0.13, 250] },
  google: { light: [0.5, 0.13, 300], dark: [0.72, 0.13, 300] },
  aws: { light: [0.54, 0.13, 55], dark: [0.74, 0.13, 55] },
  habana: { light: [0.5, 0.08, 200], dark: [0.78, 0.1, 200] },
  unknown: { light: [0.5, 0, 0], dark: [0.72, 0, 0] },
}

/** The CSS colour of a vendor's tint; unknown vendors get the neutral one. */
export function vendorTint(vendor: string): string {
  return `var(--accel-${vendor in VENDOR_TINTS ? vendor : 'unknown'})`
}

/** Usage levels of a requested fraction. */
export type UsageLevel = 'ok' | 'warn' | 'high'

/**
 * Usage bar colours, as `--usage-<level>`: green, amber, red. AA (4.5:1) on
 * the background, card and muted bar track in both themes.
 */
export const USAGE_TOKENS: Record<UsageLevel, ThemeColor> = {
  ok: { light: [0.5, 0.13, 150], dark: [0.72, 0.13, 150] },
  warn: { light: [0.52, 0.1, 70], dark: [0.78, 0.13, 75] },
  high: { light: [0.5, 0.13, 27], dark: [0.72, 0.13, 27] },
}

/** usageLevel: green under 70%, amber from 70% to 90%, red above 90%. */
export function usageLevel(fraction: number): UsageLevel {
  if (fraction > 0.9) return 'high'
  if (fraction >= 0.7) return 'warn'
  return 'ok'
}

const FAMILY_BADGE: [prefix: string, badge: string][] = [
  ['Hopper', 'Hopper'],
  ['Blackwell', 'Blackwell'],
  ['Ampere', 'Ampere'],
  ['Ada', 'Ada'],
  ['Turing', 'Turing'],
  ['Volta', 'Volta'],
  ['CDNA', 'CDNA'],
]

/** Accelerators whose family is the device line itself. */
const VENDOR_BADGE: Record<string, string> = { google: 'TPU', aws: 'Neuron', habana: 'Gaudi' }

/**
 * familyBadge is the short badge text of an accelerator: the family
 * (`Hopper`, `Blackwell`, `Ampere`, `Ada`, `Turing`, `Volta`, `CDNA`), the
 * device line for TPU, Neuron and Gaudi, else `?`.
 */
export function familyBadge(a: Pick<Accelerator, 'vendor' | 'family'>): string {
  for (const [prefix, badge] of FAMILY_BADGE) if (a.family.startsWith(prefix)) return badge
  return VENDOR_BADGE[a.vendor] ?? '?'
}

const VENDOR_NAME: Record<string, string> = {
  nvidia: 'NVIDIA',
  amd: 'AMD',
  intel: 'Intel',
  google: 'Google',
  aws: 'AWS',
  habana: 'Habana',
}

/** vendorName is the display name of a vendor key. */
export function vendorName(vendor: string): string {
  return VENDOR_NAME[vendor] ?? vendor
}

const MEMORY_TYPE = /^(hbm\d*e?|pcie|sxm\d*)$/i

/**
 * shortProduct shortens a product label for display, like the backend's
 * Accelerator column: `NVIDIA-H100-80GB-HBM3` becomes `H100 80GB`.
 */
export function shortProduct(product: string): string {
  let p = product.trim()
  for (const pre of ['NVIDIA-', 'NVIDIA ']) {
    if (p.toUpperCase().startsWith(pre)) {
      p = p.slice(pre.length)
      break
    }
  }
  return p
    .split(/[-_ ]+/)
    .filter((t) => t && !MEMORY_TYPE.test(t))
    .join(' ')
}

/** displayFamily drops the vendor suffix of `Unknown (<vendor>)`. */
export function displayFamily(family: string): string {
  return family.startsWith('Unknown') ? 'Unknown' : family
}

/**
 * acceleratorLabel is `"<product> (<family>) accelerator"`, with `MIG`
 * before `accelerator` on MIG nodes; the vendor stands in for a missing product.
 */
export function acceleratorLabel(a: Pick<Accelerator, 'vendor' | 'family' | 'product'> & { mig?: boolean }): string {
  const product = shortProduct(a.product) || vendorName(a.vendor)
  return `${product} (${displayFamily(a.family)})${a.mig ? ' MIG' : ''} accelerator`
}
