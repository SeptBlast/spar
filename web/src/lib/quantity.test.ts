import { describe, expect, it } from 'vitest'
import { parseQuantity } from './quantity'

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
