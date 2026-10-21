import { describe, expect, it } from 'vitest'
import css from '../../styles.css?raw'
import { contrastRatio, oklchToSrgb } from '@/features/catalog/color'
import { USAGE_TOKENS, usageLevel, VENDOR_TINTS } from './familyTokens'

function token(block: ':root' | '.dark', name: string): string {
  const start = css.indexOf(`${block} {`)
  const body = css.slice(start, css.indexOf('}', start))
  const m = body.match(new RegExp(`--${name}:\\s*([^;]+);`))
  if (!m) throw new Error(`${block} --${name} missing`)
  return m[1].trim()
}

function parseOklch(v: string): [number, number, number] {
  const m = v.match(/oklch\(\s*([\d.]+)\s+([\d.]+)\s+([\d.]+)\s*\)/)
  if (!m) throw new Error(`not oklch: ${v}`)
  return [Number(m[1]), Number(m[2]), Number(m[3])]
}

const fmt = ([l, c, h]: readonly [number, number, number]) => `oklch(${l} ${c} ${h})`

/** Every token must match styles.css, be in sRGB gamut and pass AA (4.5:1) on each background. */
function checkTokens(prefix: string, tokens: Record<string, { light: readonly [number, number, number]; dark: readonly [number, number, number] }>, bgs: string[]) {
  for (const [name, v] of Object.entries(tokens)) {
    for (const theme of ['light', 'dark'] as const) {
      const block = theme === 'light' ? ':root' : '.dark'
      expect(token(block, `${prefix}-${name}`), `${theme} --${prefix}-${name}`).toBe(fmt(v[theme]))
      const fg = oklchToSrgb(...v[theme])
      for (const ch of fg) {
        expect(ch).toBeGreaterThanOrEqual(-1e-4)
        expect(ch).toBeLessThanOrEqual(1 + 1e-4)
      }
      for (const bgName of bgs) {
        const bg = oklchToSrgb(...parseOklch(token(block, bgName)))
        const ratio = contrastRatio(fg, bg)
        if (ratio < 4.5) throw new Error(`${theme} --${prefix}-${name} on ${bgName}: ${ratio.toFixed(2)}`)
      }
    }
  }
}

describe('familyTokens', () => {
  it('vendor tints match styles.css and pass AA on table rows (plain and selected) in both themes', () => {
    expect(Object.keys(VENDOR_TINTS).sort()).toEqual(['amd', 'aws', 'google', 'habana', 'intel', 'nvidia', 'unknown'])
    checkTokens('accel', VENDOR_TINTS, ['background', 'accent', 'card'])
  })

  it('usage colours match styles.css and pass AA on the card in both themes', () => {
    checkTokens('usage', USAGE_TOKENS, ['background', 'card', 'muted'])
  })

  it('usage level: green under 70%, amber 70-90%, red above 90%', () => {
    expect(usageLevel(0)).toBe('ok')
    expect(usageLevel(0.69)).toBe('ok')
    expect(usageLevel(0.7)).toBe('warn')
    expect(usageLevel(0.9)).toBe('warn')
    expect(usageLevel(0.91)).toBe('high')
    expect(usageLevel(1)).toBe('high')
  })
})
