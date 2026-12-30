import { describe, expect, it } from 'vitest'
import type { CloudCluster } from '@/transport/types'
import { nextBatch } from './batch'

const clusters = (n: number, context: (i: number) => string): CloudCluster[] =>
  Array.from({ length: n }, (_, i) => ({
    key: `${i}`,
    id: `${i}`,
    provider: 'eks',
    name: `${i}`,
    scope: 'work',
    location: 'ap-south-1',
    context: context(i),
    server: '',
    state: 'new',
  }))

describe('nextBatch', () => {
  it('takes at most 25 short entries', () => {
    expect(nextBatch(clusters(60, (i) => `c${i}`))).toHaveLength(25)
    expect(nextBatch(clusters(3, (i) => `c${i}`))).toHaveLength(3)
  })

  it('takes fewer when they wrap, and always at least one', () => {
    // 90 characters: two rows each, in the 32 left by the fixed text and title.
    expect(nextBatch(clusters(60, (i) => `${i}`.padEnd(90, 'x')))).toHaveLength(16)
    expect(nextBatch(clusters(2, () => 'x'.repeat(5000)))).toHaveLength(1)
  })
})
