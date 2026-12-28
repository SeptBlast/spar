import { screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { ObjectRef } from '@/transport/types'
import { ObjectDiff } from './ObjectDiff'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const SECRET: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'secrets' }, namespace: 'ml', name: 'db' }

const WEB: ObjectRef = { cluster: 'c1', gvr: { group: 'apps', version: 'v1', resource: 'deployments' }, namespace: 'ml', name: 'web' }

/** One cluster's copy of the Deployment, with its own server-managed noise. */
const deployment = (cluster: string, replicas: number, image: string) => `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: ml
  uid: uid-${cluster}
  resourceVersion: "rv-${cluster}"
  managedFields:
  - manager: manager-${cluster}
spec:
  replicas: ${replicas}
  template:
    spec:
      containers:
      - name: web
        image: ${image}
status:
  readyReplicas: ${replicas}
`

describe('ObjectDiff', () => {
  it('diffs a same-named Deployment across clusters, showing spec changes and no server noise', async () => {
    await renderWithSpar(<ObjectDiff left={WEB} onOpenChange={() => {}} />, {
      ListClusters: async () => [clusterInfo('c1', { state: 'ready' }), clusterInfo('c2', { state: 'ready' })],
      Get: async (ref) =>
        ({ yaml: ref.cluster === 'c1' ? deployment('c1', 2, 'web:1.0') : deployment('c2', 5, 'web:2.0') }) as never,
    })
    const left = (await screen.findByTestId('diff-original')).textContent!
    const right = screen.getByTestId('diff-modified').textContent!
    // The two sides differ in exactly the two real changes.
    const expected = (replicas: number, image: string) => `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: ml
spec:
  replicas: ${replicas}
  template:
    spec:
      containers:
        - image: ${image}
          name: web
`
    expect(left).toBe(expected(2, 'web:1.0'))
    expect(right).toBe(expected(5, 'web:2.0'))
  })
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
