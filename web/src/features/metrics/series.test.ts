import { describe, expect, it } from 'vitest'
import type { MetricsLine } from '@/transport/types'
import { formatValue, isolatedPoints, seriesName, toAligned } from './series'

const line = (values: (number | null)[], labels: Record<string, string> = {}): MetricsLine => ({
  labels,
  points: values.map((v, i) => ({ t: 1_000_000 + i * 15_000, v })),
})

describe('toAligned', () => {
  it('keeps every step without a sample as a gap, never a zero', () => {
    expect(toAligned([line([1, null, 3, null], { container: 'app' }), line([null, 0, null, null])])).toEqual([
      [1000, 1015, 1030, 1045],
      [1, null, 3, null],
      [null, 0, null, null],
    ])
  })

  it('has no data without series', () => {
    expect(toAligned([])).toEqual([[]])
  })
})

describe('isolatedPoints', () => {
  it('picks the samples no line reaches: a gap or the edge on both sides', () => {
    expect(isolatedPoints([1, null, 2, 3, null, 4, null, null, 5])).toEqual([0, 5, 8])
    expect(isolatedPoints([null, 7, null])).toEqual([1])
    expect(isolatedPoints([7])).toEqual([0])
  })

  it('leaves the default markers alone when every sample is on a line', () => {
    expect(isolatedPoints([1, 2, null, 0, 0])).toBeNull()
    expect(isolatedPoints([null, null])).toBeNull()
  })
})

describe('formatValue', () => {
  it('shows IEC bytes, rates, and cores as millicores under one', () => {
    expect(formatValue('bytes', 1.5 * 2 ** 30)).toBe('1.5Gi')
    expect(formatValue('bytes/s', 2 ** 20)).toBe('1Mi/s')
    expect(formatValue('cores', 0.25)).toBe('250m')
    expect(formatValue('cores', 2.5)).toBe('2.5')
    expect(formatValue('cores', 0.0004)).toBe('0.4m')
    expect(formatValue('cores', 0.0095)).toBe('9.5m')
    expect(formatValue('cores', 0)).toBe('0')
  })
})

describe('GPU values', () => {
  it('formats percent, celsius and watts, and names a MIG instance', () => {
    expect(formatValue('percent', 75.4)).toBe('75%')
    expect(formatValue('celsius', 61)).toBe('61 °C')
    expect(formatValue('watts', 301.4)).toBe('301 W')
    expect(seriesName({ gpu: '1' }, 'GPU')).toBe('1')
    expect(seriesName({ gpu: '1', GPU_I_ID: '3' }, 'GPU')).toBe('1/3')
  })
})

describe('seriesName', () => {
  it('names a series by its container or direction label', () => {
    expect(seriesName({ container: 'app' }, 'CPU')).toBe('app')
    expect(seriesName({ direction: 'receive' }, 'Network')).toBe('receive')
    expect(seriesName({}, 'CPU')).toBe('CPU')
  })
})
