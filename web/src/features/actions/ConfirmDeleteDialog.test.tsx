import { renderHook, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { SparProvider } from '@/app/SparContext'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { createMemoryTransport } from '@/transport/memory'
import type { DeleteOptions, ObjectRef } from '@/transport/types'
import { ConfirmDeleteDialog } from './ConfirmDeleteDialog'
import { READ_ONLY_TOOLTIP, useClusterGuards } from './useClusterGuards'

const PODS = { group: '', version: 'v1', resource: 'pods' }
const ref = (name: string): ObjectRef => ({ cluster: 'c1', gvr: PODS, namespace: 'default', name })

function deleteCalls(calls: unknown[][]) {
  return calls.filter((c) => c[0] === 'Delete').map((c) => [(c[1] as ObjectRef).name, (c[2] as DeleteOptions).confirm])
}

describe('ConfirmDeleteDialog', () => {
  it('requires the exact name on a production cluster and passes it as confirm', async () => {
    const onOpenChange = vi.fn()
    const onDeleted = vi.fn()
    const { t } = await renderWithSpar(
      <ConfirmDeleteDialog open targets={[ref('web-1')]} production readOnly={false} onOpenChange={onOpenChange} onDeleted={onDeleted} />,
      { Delete: async () => {} },
    )
    const del = screen.getByRole('button', { name: 'Delete' })
    expect(del).toBeDisabled()
    const input = screen.getByRole('textbox', { name: 'Type web-1 to confirm' })
    await userEvent.type(input, 'web-')
    expect(del).toBeDisabled()
    await userEvent.type(input, '2')
    expect(del).toBeDisabled()
    await userEvent.clear(input)
    await userEvent.type(input, 'web-1')
    expect(del).toBeEnabled()
    await userEvent.click(del)
    await waitFor(() => expect(onDeleted).toHaveBeenCalledWith([ref('web-1')]))
    expect(deleteCalls(t.calls)).toEqual([['web-1', 'web-1']])
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('is a simple confirmation off production', async () => {
    const onDeleted = vi.fn()
    const { t } = await renderWithSpar(
      <ConfirmDeleteDialog open targets={[ref('web-1')]} production={false} readOnly={false} onOpenChange={() => {}} onDeleted={onDeleted} />,
      { Delete: async () => {} },
    )
    expect(screen.queryByRole('textbox')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(onDeleted).toHaveBeenCalled())
    expect(deleteCalls(t.calls)).toEqual([['web-1', '']])
  })

  it('bulk delete on production asks for "delete <count>" instead of each name', async () => {
    const onDeleted = vi.fn()
    const targets = [ref('a'), ref('b'), ref('c')]
    const { t } = await renderWithSpar(
      <ConfirmDeleteDialog open targets={targets} production readOnly={false} onOpenChange={() => {}} onDeleted={onDeleted} />,
      { Delete: async () => {} },
    )
    const del = screen.getByRole('button', { name: 'Delete 3 objects' })
    const input = screen.getByRole('textbox', { name: 'Type delete 3 to confirm' })
    await userEvent.type(input, 'delete 2')
    expect(del).toBeDisabled()
    await userEvent.clear(input)
    await userEvent.type(input, 'delete 3')
    expect(del).toBeEnabled()
    await userEvent.click(del)
    await waitFor(() => expect(onDeleted).toHaveBeenCalledWith(targets))
    expect(deleteCalls(t.calls).sort()).toEqual([
      ['a', 'a'],
      ['b', 'b'],
      ['c', 'c'],
    ])
  })

  it('keeps the dialog open and lists failures', async () => {
    const onOpenChange = vi.fn()
    const onDeleted = vi.fn()
    await renderWithSpar(
      <ConfirmDeleteDialog open targets={[ref('a'), ref('b')]} production={false} readOnly={false} onOpenChange={onOpenChange} onDeleted={onDeleted} />,
      {
        Delete: async (r) => {
          if (r.name === 'b') throw JSON.stringify({ code: 'forbidden', message: 'pods "b" is forbidden' })
        },
      },
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete 2 objects' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('b: pods "b" is forbidden')
    expect(onDeleted).toHaveBeenCalledWith([ref('a')])
    expect(onOpenChange).not.toHaveBeenCalledWith(false)
  })

  it('a retry after a partial failure resends only the failed targets', async () => {
    const onOpenChange = vi.fn()
    const onDeleted = vi.fn()
    let failB = true
    const { t } = await renderWithSpar(
      <ConfirmDeleteDialog
        open
        targets={[ref('a'), ref('b'), ref('c')]}
        production
        readOnly={false}
        onOpenChange={onOpenChange}
        onDeleted={onDeleted}
      />,
      {
        Delete: async (r) => {
          if (r.name === 'b' && failB) throw JSON.stringify({ code: 'unreachable', message: 'timeout' })
        },
      },
    )
    await userEvent.type(screen.getByRole('textbox', { name: 'Type delete 3 to confirm' }), 'delete 3')
    await userEvent.click(screen.getByRole('button', { name: 'Delete 3 objects' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('b: timeout')
    expect(onDeleted).toHaveBeenLastCalledWith([ref('a'), ref('c')])
    // Only b is left: the dialog says so and the confirmation stays valid.
    const retry = screen.getByRole('button', { name: 'Retry 1 failed' })
    expect(retry).toBeEnabled()
    failB = false
    await userEvent.click(retry)
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
    expect(onDeleted).toHaveBeenLastCalledWith([ref('b')])
    expect(deleteCalls(t.calls).map((c) => c[0]).sort()).toEqual(['a', 'b', 'b', 'c'])
    expect(deleteCalls(t.calls).filter((c) => c[0] === 'b')).toEqual([
      ['b', 'b'],
      ['b', 'b'],
    ])
  })

  it('never deletes on a read-only cluster', async () => {
    const { t } = await renderWithSpar(
      <ConfirmDeleteDialog open targets={[ref('a'), ref('b')]} production={false} readOnly onOpenChange={() => {}} />,
      { Delete: async () => {} },
    )
    const del = screen.getByRole('button', { name: 'Delete 2 objects' })
    expect(del).toBeDisabled()
    expect(del.closest('[title]')).toHaveAttribute('title', READ_ONLY_TOOLTIP)
    expect(deleteCalls(t.calls)).toEqual([])
  })
})

describe('useClusterGuards', () => {
  it('reads the production and read-only tags of a cluster', async () => {
    const t = createMemoryTransport({
      ListClusters: async () => [clusterInfo('p', { tags: { production: true, readOnly: true } }), clusterInfo('d')],
    })
    const clusters = createClusterStore(t)
    await clusters.getState().start()
    const wrapper = ({ children }: { children: ReactNode }) => (
      <SparProvider transport={t} clusters={clusters}>
        {children}
      </SparProvider>
    )
    expect(renderHook(() => useClusterGuards('p'), { wrapper }).result.current).toEqual({ production: true, readOnly: true })
    expect(renderHook(() => useClusterGuards('d'), { wrapper }).result.current).toEqual({ production: false, readOnly: false })
    expect(renderHook(() => useClusterGuards(null), { wrapper }).result.current).toEqual({ production: false, readOnly: false })
  })
})
