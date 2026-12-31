import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { useSettingsDialog } from '@/features/settings/settingsDialogStore'
import { usePanes } from '@/state/panes'
import { renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import { SparError } from '@/transport/transport'
import type { CostLine, CostSummary } from '@/transport/types'
import { CostView } from './CostView'

const line = (over: Partial<CostLine>): CostLine => ({
  namespace: 'ml',
  pods: 1,
  cpuHour: 0,
  memoryHour: 0,
  gpuHour: 0,
  total: 0,
  month: 0,
  defaultGpu: false,
  ...over,
})

const SUMMARY: CostSummary = {
  currency: 'EUR',
  priced: true,
  namespaces: [line({ namespace: 'web', total: 0.5, month: 365 }), line({ namespace: 'ml', total: 5.06, month: 3693.8 })],
  workloads: [
    line({ namespace: 'web', owner: 'Deployment/front', total: 0.5, month: 365 }),
    line({ namespace: 'ml', owner: 'Deployment/train', pods: 2, gpuHour: 5, total: 5.06, month: 3693.8, defaultGpu: true }),
  ],
  unpriced: ['Tesla-T4'],
  source: 'default',
}

const show = (handlers: MemoryHandlers) => renderWithSpar(<CostView paneId="pane-1" />, handlers)

const rows = (name: string) =>
  within(screen.getByRole('table', { name }))
    .getAllByRole('row')
    .slice(1)
    .map((r) => r.textContent)

beforeEach(() => useSettingsDialog.setState({ open: false, tab: undefined, cluster: undefined }))

describe('CostView', () => {
  it('lists namespaces and workloads by total in the configured currency', async () => {
    await show({ CostSummary: async () => SUMMARY })
    await screen.findByRole('table', { name: 'Cost by namespace' })
    expect(rows('Cost by namespace')[0]).toContain('ml')
    expect(rows('Cost by namespace')[0]).toContain('5.06')
    expect(rows('Cost by namespace')[0]).toContain('3,693.80')
    expect(rows('Cost by namespace')[1]).toContain('web')
    expect(rows('Cost by workload')[0]).toContain('Deployment/train')
    expect(rows('Cost by workload')[1]).toContain('Deployment/front')
    expect(screen.getAllByRole('columnheader', { name: 'Per month (EUR)' })).toHaveLength(2)
    const [gpu, cpuOnly] = within(screen.getByRole('table', { name: 'Cost by workload' }))
      .getAllByRole('row')
      .slice(1)
    expect(within(gpu).getByText('default GPU price')).toBeInTheDocument()
    expect(within(cpuOnly).queryByText('default GPU price')).toBeNull()
    expect(screen.getByRole('status')).toHaveTextContent('Tesla-T4')
  })

  it('shows the notices, marks MIG rows and does not round small costs to nothing', async () => {
    await show({
      CostSummary: async () => ({
        ...SUMMARY,
        notices: ['No permission to list pods in team-b: left out'],
        namespaces: [line({ namespace: 'tiny', cpuHour: 0.00001, total: 0.00001, month: 0.0073, mig: true })],
        workloads: [line({ namespace: 'web', owner: 'Deployment/front' })],
      }),
    })
    await screen.findByRole('table', { name: 'Cost by namespace' })
    expect(screen.getByRole('note')).toHaveTextContent('No permission to list pods in team-b: left out')
    const tiny = rows('Cost by namespace')[0]
    expect(tiny).toContain('<0.0001')
    expect(tiny).toContain('<0.01')
    expect(tiny).toContain('MIG slices priced as whole GPUs')
    expect(rows('Cost by workload')[0]).not.toContain('<')
    expect(rows('Cost by workload')[0]).not.toContain('MIG')
  })

  it('links to the price settings when no price is set', async () => {
    await show({ CostSummary: async () => ({ ...SUMMARY, priced: false, namespaces: [], workloads: [], unpriced: [] }) })
    await userEvent.click(await screen.findByRole('button', { name: 'Set prices in Settings' }))
    expect(useSettingsDialog.getState()).toMatchObject({ open: true, tab: 'prices' })
    expect(screen.queryByRole('table')).toBeNull()
  })

  it.each([
    ['default', 'Default prices'],
    ['cluster', 'Prices for this cluster'],
  ] as const)('says the prices are %s and links to them', async (source, text) => {
    await show({ CostSummary: async () => ({ ...SUMMARY, source }) })
    expect(await screen.findByText(text)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Edit prices' }))
    expect(useSettingsDialog.getState()).toMatchObject({ open: true, tab: 'prices', cluster: 'c1' })
  })

  it('asks for the pane namespaces, the typed ones, and again on Refresh', async () => {
    const { t } = await show({
      CostSummary: async (_id, namespaces) => {
        if (namespaces.length === 0) throw new SparError('forbidden', 'no cluster-wide access to pods; select a namespace')
        return SUMMARY
      },
    })
    expect(await screen.findByRole('alert')).toHaveTextContent('select a namespace')
    const calls = () => t.calls.filter((c) => c[0] === 'CostSummary').map((c) => c[2])
    await userEvent.type(screen.getByRole('textbox', { name: 'Namespaces' }), 'ml, web{enter}')
    await screen.findByRole('table', { name: 'Cost by namespace' })
    expect(calls()).toEqual([[], ['ml', 'web']])
    await userEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(calls()).toHaveLength(3))
    act(() => usePanes.getState().update('pane-1', { namespaces: ['ml'] }))
    await waitFor(() => expect(calls().at(-1)).toEqual(['ml']))
  })
})
