import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { renderWithSpar } from '@/test/spar'
import type { DeleteOptions, ObjectRef } from '@/transport/types'
import { ConfirmDeleteDialog } from './ConfirmDeleteDialog'

const ref = (cluster: string, name: string): ObjectRef => ({
  cluster,
  gvr: { group: '', version: 'v1', resource: 'pods' },
  namespace: 'shop',
  name,
})

const guards = {
  dev: { name: 'dev', production: false, readOnly: false },
  eu: { name: 'eu', production: true, readOnly: false },
  us: { name: 'us', production: true, readOnly: false },
  audit: { name: 'audit', production: false, readOnly: true },
}

describe('ConfirmDeleteDialog across clusters', () => {
  it('sends one DeleteMany per cluster, each production one with its own count, and leaves read-only ones out', async () => {
    const { t } = await renderWithSpar(
      <ConfirmDeleteDialog
        open
        targets={[ref('dev', 'a'), ref('eu', 'b'), ref('us', 'c'), ref('us', 'd'), ref('audit', 'e')]}
        production={false}
        readOnly={false}
        clusterGuards={guards}
        onOpenChange={() => {}}
      />,
      { DeleteMany: async (refs) => refs.map((r) => ({ ref: r })) },
    )
    expect(screen.getByRole('note')).toHaveTextContent('audit: shop/e')
    const del = screen.getByRole('button', { name: 'Delete 4 objects' })
    await userEvent.type(screen.getByRole('textbox', { name: 'Type delete 1 to confirm on eu' }), 'delete 1')
    expect(del).toBeDisabled()
    await userEvent.type(screen.getByRole('textbox', { name: 'Type delete 2 to confirm on us' }), 'delete 2')
    await userEvent.click(del)
    const calls = () => t.calls.filter((c) => c[0] === 'DeleteMany')
    await waitFor(() => expect(calls()).toHaveLength(3))
    expect(calls().map((c) => [(c[1] as ObjectRef[]).map((r) => r.name), (c[2] as DeleteOptions).confirm])).toEqual([
      [['a'], ''],
      [['b'], 'delete 1'],
      [['c', 'd'], 'delete 2'],
    ])
  })

  it('reports one cluster failing as a whole without hiding the others', async () => {
    const onDeleted = vi.fn()
    await renderWithSpar(
      <ConfirmDeleteDialog
        open
        targets={[ref('dev', 'a'), ref('qa', 'b')]}
        production={false}
        readOnly={false}
        onOpenChange={() => {}}
        onDeleted={onDeleted}
      />,
      {
        DeleteMany: async (refs) => {
          if (refs[0].cluster === 'qa') throw JSON.stringify({ code: 'unreachable', message: 'timeout' })
          return refs.map((r) => ({ ref: r }))
        },
      },
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete 2 objects' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('qa: b: timeout')
    expect(onDeleted).toHaveBeenCalledWith([ref('dev', 'a')])
  })
})
