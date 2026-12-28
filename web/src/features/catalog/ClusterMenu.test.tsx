import { fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { useClusterStore } from '@/app/spar'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import { ClusterMenu } from './ClusterMenu'

function Row({ onClick }: { onClick(): void }) {
  const store = useClusterStore()
  return (
    <div onClick={onClick}>
      <ClusterMenu info={clusterInfo('c1')} store={store}>
        <span>c1 row</span>
      </ClusterMenu>
    </div>
  )
}

async function markReadOnly(failure: SparError) {
  const onClick = vi.fn()
  const r = await renderWithSpar(<Row onClick={onClick} />, {
    SetClusterTags: async () => {
      throw failure
    },
  })
  fireEvent.contextMenu(screen.getByText('c1 row'))
  await userEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Read-only' }))
  await waitFor(() => expect(r.t.calls.some((c) => c[0] === 'SetClusterTags')).toBe(true))
  return onClick
}

describe('ClusterMenu tags', () => {
  it('reports a failed save', async () => {
    const onClick = await markReadOnly(new SparError('internal', 'write config.yaml: disk full'))
    expect(await screen.findByRole('alert')).toHaveTextContent('write config.yaml: disk full')
    await userEvent.click(screen.getByRole('button', { name: 'OK' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    // Closing the report does not activate the row underneath.
    expect(onClick).not.toHaveBeenCalled()
  })

  it('stays quiet when the user cancels the confirmation', async () => {
    await markReadOnly(new SparError('forbidden', 'cancelled by user'))
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})
