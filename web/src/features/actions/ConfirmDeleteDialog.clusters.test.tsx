import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { renderWithSpar } from '@/test/spar'
import type { ObjectRef } from '@/transport/types'
import { ConfirmDeleteDialog, DELETE_CONCURRENCY } from './ConfirmDeleteDialog'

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
  it('asks each production cluster its own confirmation and leaves read-only ones out', async () => {
    const { t } = await renderWithSpar(
      <ConfirmDeleteDialog
        open
        targets={[ref('dev', 'a'), ref('eu', 'b'), ref('us', 'c'), ref('us', 'd'), ref('audit', 'e')]}
        production={false}
        readOnly={false}
        clusterGuards={guards}
        onOpenChange={() => {}}
      />,
      { Delete: async () => {} },
    )
    expect(screen.getByRole('note')).toHaveTextContent('audit: shop/e')
    const del = screen.getByRole('button', { name: 'Delete 4 objects' })
    await userEvent.type(screen.getByRole('textbox', { name: 'Type b to confirm on eu' }), 'b')
    expect(del).toBeDisabled()
    await userEvent.type(screen.getByRole('textbox', { name: 'Type delete 2 to confirm on us' }), 'delete 2')
    await userEvent.click(del)
    const calls = () => t.calls.filter((c) => c[0] === 'Delete')
    await waitFor(() => expect(calls()).toHaveLength(4))
    expect(calls().map((c) => [(c[1] as ObjectRef).name, (c[2] as { confirm: string }).confirm])).toEqual([
      ['a', ''],
      ['b', 'b'],
      ['c', 'c'],
      ['d', 'd'],
    ])
  })

  it('runs a bounded number of deletes at once and reports each failure', async () => {
    const pending: { name: string; done(ok: boolean): void }[] = []
    let started = 0
    await renderWithSpar(
      <ConfirmDeleteDialog
        open
        targets={Array.from({ length: 10 }, (_, i) => ref('dev', `p${i}`))}
        production={false}
        readOnly={false}
        onOpenChange={() => {}}
      />,
      {
        Delete: (r) => {
          started++
          return new Promise<void>((resolve, reject) => {
            pending.push({
              name: r.name,
              done: (ok) => (ok ? resolve() : reject(JSON.stringify({ code: 'forbidden', message: 'denied' }))),
            })
          })
        },
      },
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete 10 objects' }))
    expect(started).toBe(DELETE_CONCURRENCY)
    while (pending.length > 0) {
      const next = pending.shift()!
      await act(async () => next.done(next.name !== 'p7'))
      expect(pending.length).toBeLessThanOrEqual(DELETE_CONCURRENCY)
    }
    expect(started).toBe(10)
    expect(screen.getByRole('alert')).toHaveTextContent('p7: denied')
    expect(screen.getByRole('button', { name: 'Retry 1 failed' })).toBeEnabled()
  })
})
