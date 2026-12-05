import { describe, expect, it } from 'vitest'
import { RingBuffer } from './ringBuffer'

describe('RingBuffer', () => {
  it('ringBuffer keeps last N in order', () => {
    const b = new RingBuffer<number>(3)
    b.push([1, 2])
    b.push([3, 4, 5])
    expect(b.toArray()).toEqual([3, 4, 5])
    expect(b.length).toBe(3)
  })

  it('defaults to 100k and keeps order below capacity', () => {
    const b = new RingBuffer<string>()
    expect(b.capacity).toBe(100_000)
    b.push(['a', 'b'])
    expect(b.toArray()).toEqual(['a', 'b'])
  })

  it('handles a batch larger than the capacity', () => {
    const b = new RingBuffer<number>(3)
    b.push([1, 2, 3, 4, 5, 6, 7])
    expect(b.toArray()).toEqual([5, 6, 7])
  })

  it('indexes by position and by absolute sequence', () => {
    const b = new RingBuffer<number>(3)
    b.push([10, 11, 12, 13])
    expect(b.at(0)).toBe(11)
    expect(b.at(2)).toBe(13)
    expect(b.at(3)).toBeUndefined()
    // 4 pushed, 3 kept: the oldest kept has sequence 1.
    expect(b.firstSeq).toBe(1)
    expect(b.nextSeq).toBe(4)
    expect(b.atSeq(1)).toBe(11)
    expect(b.atSeq(0)).toBeUndefined()
  })

  it('clear empties it', () => {
    const b = new RingBuffer<number>(3)
    b.push([1, 2])
    b.clear()
    expect(b.length).toBe(0)
    expect(b.toArray()).toEqual([])
    b.push([9])
    expect(b.toArray()).toEqual([9])
  })
})
