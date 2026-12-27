import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { SparProvider } from '@/app/SparContext'
import { renderWithSpar } from '@/test/spar'
import type { GetOptions, KubeObject, ObjectRef } from '@/transport/types'
import { ConflictDialog } from './ConflictDialog'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const REF: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'configmaps' }, namespace: 'default', name: 'cfg' }
const obj = (yaml: string, rv: string): KubeObject => ({ ref: REF, yaml, resourceVersion: rv, kind: 'ConfigMap' })

describe('ConflictDialog', () => {
  it('shows mine on the left and the latest server YAML on the right', async () => {
    await renderWithSpar(
      <ConflictDialog objRef={REF} mine="data: mine" reveal={false} onApplied={() => {}} onDiscard={() => {}} onCancel={() => {}} />,
      { Get: async () => obj('data: theirs', '7') },
    )
    expect(await screen.findByTestId('diff-original')).toHaveTextContent('data: mine')
    expect(await screen.findByTestId('diff-modified')).toHaveTextContent('data: theirs')
  })

  it('reapply uses the latest resourceVersion', async () => {
    const onApplied = vi.fn()
    const { t } = await renderWithSpar(
      <ConflictDialog objRef={REF} mine="data: mine" reveal={false} onApplied={onApplied} onDiscard={() => {}} onCancel={() => {}} />,
      {
        Get: async () => obj('data: theirs', '7'),
        Apply: async (_r, yaml) => obj(yaml, '8'),
      },
    )
    await screen.findByText('data: theirs')
    await userEvent.click(screen.getByRole('button', { name: 'Re-apply mine on latest' }))
    await waitFor(() => expect(onApplied).toHaveBeenCalledWith(obj('data: mine', '8')))
    expect(t.calls.filter((c) => c[0] === 'Apply')).toEqual([['Apply', REF, 'data: mine', '7']])
  })

  it('re-fetches the server version when it changed again', async () => {
    let rv = 7
    const onApplied = vi.fn()
    const { t } = await renderWithSpar(
      <ConflictDialog objRef={REF} mine="data: mine" reveal={false} onApplied={onApplied} onDiscard={() => {}} onCancel={() => {}} />,
      {
        Get: async () => obj(`data: theirs-${rv}`, String(rv)),
        Apply: async (_r, yaml, v) => {
          if (v !== '9') {
            rv = 9
            throw JSON.stringify({ code: 'conflict', message: 'the object has been modified' })
          }
          return obj(yaml, '10')
        },
      },
    )
    await screen.findByText('data: theirs-7')
    await userEvent.click(screen.getByRole('button', { name: 'Re-apply mine on latest' }))
    expect(await screen.findByText('data: theirs-9')).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent('changed again')
    expect(onApplied).not.toHaveBeenCalled()
    await userEvent.click(screen.getByRole('button', { name: 'Re-apply mine on latest' }))
    await waitFor(() => expect(onApplied).toHaveBeenCalled())
    expect(t.calls.filter((c) => c[0] === 'Apply').map((c) => c[3])).toEqual(['7', '9'])
  })

  it('a re-apply the user cancels shows no error', async () => {
    const onApplied = vi.fn()
    await renderWithSpar(
      <ConflictDialog objRef={REF} mine="data: mine" reveal={false} onApplied={onApplied} onDiscard={() => {}} onCancel={() => {}} />,
      {
        Get: async () => obj('data: theirs', '7'),
        Apply: async () => {
          throw JSON.stringify({ code: 'forbidden', message: 'cancelled by user' })
        },
      },
    )
    await screen.findByText('data: theirs')
    const reapply = screen.getByRole('button', { name: 'Re-apply mine on latest' })
    await userEvent.click(reapply)
    await waitFor(() => expect(reapply).toBeEnabled())
    expect(screen.queryByRole('alert')).toBeNull()
    expect(onApplied).not.toHaveBeenCalled()
  })

  it('discard hands back the server version', async () => {
    const onDiscard = vi.fn()
    await renderWithSpar(
      <ConflictDialog objRef={REF} mine="data: mine" reveal onApplied={() => {}} onDiscard={onDiscard} onCancel={() => {}} />,
      { Get: async (_r: ObjectRef, o: GetOptions) => obj(`data: theirs reveal=${o.revealSecret}`, '7') },
    )
    await screen.findByText('data: theirs reveal=true')
    await userEvent.click(screen.getByRole('button', { name: 'Discard mine' }))
    expect(onDiscard).toHaveBeenCalledWith(obj('data: theirs reveal=true', '7'))
  })

  it('disables both actions once the object is deleted', async () => {
    const onApplied = vi.fn()
    const onDiscard = vi.fn()
    const { rerender, t, clusters } = await renderWithSpar(
      <ConflictDialog objRef={REF} mine="data: mine" reveal={false} onApplied={onApplied} onDiscard={onDiscard} onCancel={() => {}} />,
      { Get: async () => obj('data: theirs', '7') },
    )
    await screen.findByText('data: theirs')
    expect(screen.getByRole('button', { name: 'Re-apply mine on latest' })).toBeEnabled()
    rerender(
      <SparProvider transport={t} clusters={clusters}>
        <ConflictDialog objRef={REF} mine="data: mine" reveal={false} deleted onApplied={onApplied} onDiscard={onDiscard} onCancel={() => {}} />
      </SparProvider>,
    )
    expect(screen.getByRole('button', { name: 'Re-apply mine on latest' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Discard mine' })).toBeDisabled()
    expect(screen.getByRole('alert')).toHaveTextContent('The object was deleted')
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeEnabled()
  })
})
