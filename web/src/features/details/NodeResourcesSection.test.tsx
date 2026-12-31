import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { ResourceSummary } from '@/transport/types'
import { NodeResourcesSection } from './NodeResourcesSection'

const summary: ResourceSummary = {
  lines: [{ name: 'cpu', capacity: '4', allocatable: '4', requested: '1', limits: '2', requestedFraction: 0.25 }],
}
const card = (
  <NodeResourcesSection cluster="c1" node="n1" resources={{ data: summary, error: null, busy: false, refresh: () => {} }} />
)

describe('NodeResourcesSection usage', () => {
  it("fills the card with this node's NodeMetrics", async () => {
    await renderWithSpar(card, { NodeMetrics: async () => ({ n1: { cpu: '1', memory: '1Gi' }, n2: { cpu: '4', memory: '1Gi' } }) })
    expect(await screen.findByRole('progressbar', { name: 'CPU used' })).toHaveAttribute('aria-valuenow', '25')
  })

  it('says why there is no usage', async () => {
    await renderWithSpar(card, {
      NodeMetrics: async () => {
        throw new SparError('not_found', 'metrics-server is not installed')
      },
    })
    expect(await screen.findByText('Usage unavailable: metrics-server is not installed')).toBeInTheDocument()
  })

  it('Refresh resources asks again after a 503 halted the polling', async () => {
    let calls = 0
    const { t } = await renderWithSpar(card, {
      NodeMetrics: async () => {
        if (++calls === 1) throw new SparError('unreachable', 'metrics-server is unavailable')
        return { n1: { cpu: '1', memory: '1Gi' } }
      },
    })
    await screen.findByText('Usage unavailable: metrics-server is unavailable')
    await userEvent.click(screen.getByRole('button', { name: 'Refresh resources' }))
    expect(await screen.findByRole('progressbar', { name: 'CPU used' })).toBeInTheDocument()
    expect(t.calls.filter((c) => c[0] === 'NodeMetrics')).toHaveLength(2)
  })

  it('says when metrics-server reports nothing for the node', async () => {
    await renderWithSpar(card, { NodeMetrics: async () => ({ n2: { cpu: '1', memory: '1Gi' } }) })
    expect(await screen.findByText('No usage reported by metrics-server for this node.')).toBeInTheDocument()
  })

  it('never asks a cluster that is not connected', async () => {
    const { t } = await renderWithSpar(card, { ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })] })
    await new Promise((r) => setTimeout(r, 20))
    expect(t.calls.filter((c) => c[0] === 'NodeMetrics')).toEqual([])
  })
})
