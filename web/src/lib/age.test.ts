import { describe, expect, it } from 'vitest'
import { formatAge } from './age'

const t0 = new Date('2026-10-20T00:00:00Z')
const after = (ms: number) => new Date(t0.getTime() + ms)
const S = 1000
const M = 60 * S
const H = 60 * M
const D = 24 * H

describe('formatAge', () => {
  it('uses kubectl-style units at the boundaries', () => {
    expect(formatAge(t0, after(0))).toBe('0s')
    expect(formatAge(t0, after(45 * S))).toBe('45s')
    expect(formatAge(t0, after(59 * S))).toBe('59s')
    expect(formatAge(t0, after(60 * S))).toBe('1m')
    expect(formatAge(t0, after(12 * M + 30 * S))).toBe('12m')
    expect(formatAge(t0, after(59 * M + 59 * S))).toBe('59m')
    expect(formatAge(t0, after(60 * M))).toBe('1h')
    expect(formatAge(t0, after(5 * H))).toBe('5h')
    expect(formatAge(t0, after(23 * H + 59 * M))).toBe('23h')
    expect(formatAge(t0, after(25 * H))).toBe('1d')
    expect(formatAge(t0, after(3 * D))).toBe('3d')
    expect(formatAge(t0, after(364 * D))).toBe('364d')
    expect(formatAge(t0, after(365 * D))).toBe('1y')
    expect(formatAge(t0, after(2 * 365 * D + D))).toBe('2y')
  })

  it('clamps clock skew (created in the future) to 0s', () => {
    expect(formatAge(after(5 * S), t0)).toBe('0s')
  })

  it('renders an unknown creation time as empty', () => {
    expect(formatAge(new Date(Number.NaN), t0)).toBe('')
  })
})
