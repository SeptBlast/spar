import { describe, expect, it } from 'vitest'
import { formatQuantity, parseQuantity } from './quantity'

describe('parseQuantity', () => {
  it('parses CPU and memory quantities to base units', () => {
    expect(parseQuantity('250m')).toBeCloseTo(0.25)
    expect(parseQuantity('2')).toBe(2)
    expect(parseQuantity('1500m')).toBeCloseTo(1.5)
    expect(parseQuantity('1234567n')).toBeCloseTo(0.001234567)
    expect(parseQuantity('5u')).toBeCloseTo(0.000005)
    expect(parseQuantity('128Mi')).toBe(128 * 2 ** 20)
    expect(parseQuantity('2Gi')).toBe(2 * 2 ** 30)
    expect(parseQuantity('100Ki')).toBe(102400)
    expect(parseQuantity('1k')).toBe(1000)
    expect(parseQuantity('1M')).toBe(1e6)
    expect(parseQuantity('1.5G')).toBe(1.5e9)
    expect(parseQuantity('1e3')).toBe(1000)
    expect(parseQuantity('0')).toBe(0)
  })

  it('returns NaN for empty or invalid input', () => {
    expect(parseQuantity('')).toBeNaN()
    expect(parseQuantity('abc')).toBeNaN()
    expect(parseQuantity('12Xi')).toBeNaN()
  })

  it('orders Mi below Gi', () => {
    expect(parseQuantity('900Mi')).toBeLessThan(parseQuantity('1Gi'))
  })
})

describe('formatQuantity', () => {
  it('formats cores, binary bytes and counts for display', () => {
    expect(formatQuantity('cpu', '63800m')).toBe('63.8')
    expect(formatQuantity('cpu', '250m')).toBe('250m')
    expect(formatQuantity('cpu', '64')).toBe('64')
    expect(formatQuantity('memory', '1056375788Ki')).toBe('1007.4Gi')
    expect(formatQuantity('memory', '64Gi')).toBe('64Gi')
    expect(formatQuantity('ephemeral-storage', '1797394236Ki')).toBe('1.7Ti')
    expect(formatQuantity('memory', '0')).toBe('0')
    expect(formatQuantity('nvidia.com/gpu', '4')).toBe('4')
    expect(formatQuantity('pods', '')).toBe('—')
    expect(formatQuantity('memory', 'bogus')).toBe('bogus')
  })
})
