import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { usePanes } from '@/state/panes'
import { renderWithSpar } from '@/test/spar'
import type { ResourceType } from '@/transport/types'
import { ResourceSidebar } from './ResourceSidebar'
import { CATEGORY_ORDER, groupByCategory } from './resourceTypes'

function rt(kind: string, category: string, group = '', resource = kind.toLowerCase() + 's'): ResourceType {
  return { gvr: { group, version: 'v1', resource }, kind, namespaced: true, verbs: ['list', 'watch'], category, columns: [] }
}

const types = [
  rt('Widget', 'Custom Resources', 'example.com'),
  rt('Node', 'Cluster'),
  rt('Pod', 'Workloads'),
  rt('ConfigMap', 'Config'),
  rt('Role', 'Access Control', 'rbac.authorization.k8s.io'),
  rt('Service', 'Network'),
  rt('PersistentVolumeClaim', 'Storage'),
  rt('Lease', 'Other', 'coordination.k8s.io'),
  rt('Deployment', 'Workloads', 'apps'),
  rt('Mystery', 'Something New'),
]

describe('groupByCategory', () => {
  it('uses the fixed category order and files unknown categories under Other', () => {
    const groups = groupByCategory(types)
    expect(groups.map((g) => g.category)).toEqual([...CATEGORY_ORDER])
    expect(groups[0].types.map((t) => t.kind)).toEqual(['Deployment', 'Pod'])
    expect(groups.at(-1)?.types.map((t) => t.kind)).toEqual(['Lease', 'Mystery'])
  })
})

describe('ResourceSidebar', () => {
  it('lists the cluster types by category and sets the pane GVR on click', async () => {
    const { t } = await renderWithSpar(<ResourceSidebar paneId="pane-1" />, { ListResourceTypes: async () => types })
    const nav = await screen.findByRole('navigation', { name: 'Resource types' })
    expect(t.calls).toContainEqual(['ListResourceTypes', 'c1'])
    const headings = within(nav)
      .getAllByRole('heading')
      .map((h) => h.textContent)
    expect(headings).toEqual([...CATEGORY_ORDER])
    await userEvent.click(within(nav).getByRole('button', { name: 'Pod' }))
    expect(usePanes.getState().panes[0].gvr).toEqual({ group: '', version: 'v1', resource: 'pods' })
    await waitFor(() => expect(within(nav).getByRole('button', { name: 'Pod' })).toHaveAttribute('aria-current', 'page'))
  })
})
