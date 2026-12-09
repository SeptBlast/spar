import { waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { ObjectRef } from '@/transport/types'
import { ObjectDiff } from './ObjectDiff'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const SECRET: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'secrets' }, namespace: 'ml', name: 'db' }

describe('ObjectDiff', () => {
  it('never asks the backend to reveal a Secret, on either side', async () => {
    const asked: unknown[] = []
    await renderWithSpar(<ObjectDiff left={SECRET} onOpenChange={() => {}} />, {
      ListClusters: async () => [clusterInfo('c1', { state: 'ready' }), clusterInfo('c2', { state: 'ready' })],
      Get: async (ref, opts) => {
        asked.push(opts)
        return { yaml: `kind: Secret\nmetadata:\n  name: db\ndata:\n  password: '***'\n# ${ref.cluster}\n` } as never
      },
    })
    await waitFor(() => expect(asked).toHaveLength(2))
    expect(asked).toEqual([{ revealSecret: false }, { revealSecret: false }])
  })
})
