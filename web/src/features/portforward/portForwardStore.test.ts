import { waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { createMemoryTransport } from '@/transport/memory'
import type { PortForward } from '@/transport/types'
import { usePortForwards } from './portForwardStore'

const pf = (over: Partial<PortForward> = {}): PortForward => ({
  id: 'pf1', cluster: 'c1', namespace: 'ml', kind: 'service', name: 'api', port: 80, localPort: 8080, pod: 'api-1', state: 'active', ...over,
})

describe('usePortForwards', () => {
  it('loads running forwards, follows events and drops stopped ones', async () => {
    usePortForwards.setState({ forwards: [] })
    const t = createMemoryTransport({ ListPortForwards: async () => [pf()], StopPortForward: async () => {} })
    const off = usePortForwards.getState().start(t)
    await waitFor(() => expect(usePortForwards.getState().forwards).toEqual([pf()]))

    t.emit({ type: 'port-forward', portForward: pf({ state: 'reconnecting', message: 'pod gone' }) })
    expect(usePortForwards.getState().forwards[0].state).toBe('reconnecting')
    t.emit({ type: 'port-forward', portForward: pf({ state: 'stopped' }) })
    expect(usePortForwards.getState().forwards).toEqual([])
    off()
  })
})
