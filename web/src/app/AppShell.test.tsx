import { act, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { initialPanesState, usePanes } from '@/state/panes'
import { clusterInfo } from '@/test/spar'
import { createMemoryTransport } from '@/transport/memory'
import { AppShell } from './AppShell'
import { SparProvider } from './SparContext'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

async function shell(production: boolean) {
  usePanes.setState(initialPanesState())
  const t = createMemoryTransport({
    ListClusters: async () => [clusterInfo('c1', { tags: { production, readOnly: false } })],
    ConnectCluster: async () => {},
    ListResourceTypes: async () => [],
  })
  const clusters = createClusterStore(t)
  await act(async () => {
    await clusters.getState().start()
    clusters.getState().focus('c1')
  })
  render(
    <SparProvider transport={t} clusters={clusters}>
      <AppShell clusters={clusters} desktop />
    </SparProvider>,
  )
  return screen.getByTestId('app-shell')
}

describe('AppShell', () => {
  it('puts a red accent border on the shell for a production cluster', async () => {
    const root = await shell(true)
    expect(root).toHaveAttribute('data-production', 'true')
    expect(root.className).toContain('border-production')
  })

  it('has no production accent otherwise', async () => {
    const root = await shell(false)
    expect(root).not.toHaveAttribute('data-production')
    expect(root.className).not.toContain('border-production')
  })
})
