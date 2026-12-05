import { describe, expect, it } from 'vitest'
import css from '../../styles.css?raw'
import { CLUSTER_LC, clusterColor, clusterHue, contrastRatio, oklchToSrgb } from './color'

/** Reads `--name: oklch(L C H)` (or a bare number) from a styles.css block. */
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

describe('clusterColor', () => {
  it('clusterColor is stable and distinct', () => {
    const ids = [
      'arn:aws:eks:ap-south-1:123456789012:cluster/prod-uat',
      'arn:aws:eks:ap-south-1:123456789012:cluster/prod-prod',
      'gke_proj_us-central1-a_main',
      'ss-inw02',
      'ss-inw03-nvcf-cluster',
      'prod-1',
      'prod-2',
      'prod-3',
      'dev',
      'stage',
    ]
    for (const id of ids) {
      expect(clusterColor(id)).toBe(clusterColor(id))
      expect(clusterColor(id)).toMatch(/^oklch\(/)
    }
    const hues = ids.map(clusterHue)
    expect(new Set(hues).size).toBe(ids.length)
    // Neighbouring names should not land on near-identical hues.
    const near = (a: number, b: number) => Math.min(Math.abs(a - b), 360 - Math.abs(a - b)) < 10
    expect(near(clusterHue('prod-1'), clusterHue('prod-2'))).toBe(false)
    expect(near(clusterHue('prod-2'), clusterHue('prod-3'))).toBe(false)
  })

  it('uses the theme lightness/chroma tokens and the hue from the id', () => {
    expect(clusterColor('dev')).toBe(`oklch(var(--cluster-l) var(--cluster-c) ${clusterHue('dev')})`)
    expect(Number(token(':root', 'cluster-l'))).toBe(CLUSTER_LC.light.l)
    expect(Number(token(':root', 'cluster-c'))).toBe(CLUSTER_LC.light.c)
    expect(Number(token('.dark', 'cluster-l'))).toBe(CLUSTER_LC.dark.l)
    expect(Number(token('.dark', 'cluster-c'))).toBe(CLUSTER_LC.dark.c)
  })

  it('a colour override wins when set', () => {
    expect(clusterColor('dev', '#ff8800')).toBe('#ff8800')
    expect(clusterColor('dev', '  ')).toBe(clusterColor('dev'))
    expect(clusterColor('dev', undefined)).toBe(clusterColor('dev'))
  })

  it('passes AA (4.5:1) against the rail and sidebar in both themes for every hue, in sRGB gamut', () => {
    for (const theme of ['light', 'dark'] as const) {
      const block = theme === 'light' ? ':root' : '.dark'
      const { l, c } = CLUSTER_LC[theme]
      for (const bgName of ['rail', 'sidebar']) {
        const bg = oklchToSrgb(...parseOklch(token(block, bgName)))
        for (let h = 0; h < 360; h++) {
          const fg = oklchToSrgb(l, c, h)
          for (const ch of fg) {
            expect(ch).toBeGreaterThanOrEqual(-1e-4)
            expect(ch).toBeLessThanOrEqual(1 + 1e-4)
          }
          const ratio = contrastRatio(fg, bg)
          if (ratio < 4.5) throw new Error(`${theme} hue ${h} on ${bgName}: ${ratio.toFixed(2)}`)
        }
      }
    }
  })
})
