import { act, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { calls, renderHelm, resetHelm } from '@/test/helm'
import { useHelm, type HelmRequest } from './helmStore'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

beforeEach(resetHelm)

const release = { cluster: 'c1', namespace: 'team-a', name: 'web' }
const request = (r: HelmRequest) => act(() => useHelm.getState().open(r))

describe('HelmActionHost', () => {
  it('keeps a refused uninstall open with the reason, and can be retried or cancelled', async () => {
    let finish!: (reason: unknown) => void
    const { user, t, dock } = await renderHelm('releases', {
      HelmUninstall: () => new Promise((_, reject) => (finish = reject)),
    })
    request({ kind: 'uninstall', release })
    const dialog = await screen.findByRole('dialog', { name: 'Uninstall web' })
    const confirm = within(dialog).getByRole('button', { name: 'Uninstall' })
    await user.click(confirm)
    // While the call runs nothing closes the dialog or sends it twice.
    expect(confirm).toBeDisabled()
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeDisabled()
    await user.keyboard('{Escape}')
    expect(screen.getByRole('dialog')).toBeInTheDocument()

    await act(async () => finish(JSON.stringify({ code: 'conflict', message: 'another operation is in progress' })))
    expect(within(dialog).getByRole('alert')).toHaveTextContent('another operation is in progress')
    expect(confirm).toBeEnabled()
    expect(dock.getState().tabs).toEqual([])
    expect(calls(t, 'HelmUninstall')).toEqual([['HelmUninstall', 'c1', 'team-a', 'web', { keepHistory: false, confirm: '' }]])

    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(useHelm.getState().request).toBeNull()
  })

  it('starts each request afresh', async () => {
    const { user } = await renderHelm('releases', {}, { production: true, readOnly: false })
    request({ kind: 'uninstall', release })
    await user.type(await screen.findByRole('textbox', { name: 'Type web to confirm' }), 'web')
    request({ kind: 'rollback', release, revision: 1 })
    expect(await screen.findByRole('textbox', { name: 'Type web to confirm' })).toHaveValue('')
    expect(screen.getByRole('button', { name: 'Roll back' })).toBeDisabled()
  })

  it('will not mutate a read-only cluster', async () => {
    await renderHelm('releases', {}, { production: false, readOnly: true })
    request({ kind: 'rollback', release, revision: 1 })
    const confirm = await screen.findByRole('button', { name: 'Roll back' })
    expect(confirm).toBeDisabled()
    expect(confirm.parentElement).toHaveAttribute('title', 'Cluster is read-only')
  })

  it('opens the upgrade and install dialogs', async () => {
    await renderHelm('releases')
    request({ kind: 'upgrade', release })
    expect(await screen.findByRole('dialog', { name: 'Upgrade web' })).toHaveTextContent('team-a/web')
    request({ kind: 'install', cluster: 'c1', chart: 'local/site', version: '1.3.0', values: 'a: 1\n' })
    const dialog = await screen.findByRole('dialog', { name: 'Install chart' })
    expect(within(dialog).getByRole('textbox', { name: 'YAML editor' })).toHaveValue('a: 1\n')
  })
})
