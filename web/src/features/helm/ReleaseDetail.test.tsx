import { act, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { calls, detail, renderHelm, resetHelm, revisions } from '@/test/helm'
import type { MemoryHandlers } from '@/transport/memory'
import type { ClusterTags, HelmDiff } from '@/transport/types'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

beforeEach(resetHelm)

const diff: HelmDiff = {
  from: 1,
  to: 2,
  fromValues: 'replicas: 1',
  toValues: 'replicas: 2',
  fromManifest: '',
  toManifest: '',
  changes: [
    { id: '/ConfigMap/team-a/cfg', apiVersion: 'v1', kind: 'ConfigMap', namespace: 'team-a', name: 'cfg', change: 'added', current: '', new: 'a: 1' },
    { id: '/Secret/team-a/key', apiVersion: 'v1', kind: 'Secret', namespace: 'team-a', name: 'key', change: 'kept', current: 'b: 1', new: 'b: 2' },
  ],
}

async function open(over: MemoryHandlers = {}, tags?: ClusterTags) {
  const r = await renderHelm('releases', over, tags)
  await r.user.click(await screen.findByRole('button', { name: 'web' }))
  return r
}

const history = async (user: Awaited<ReturnType<typeof open>>['user']) => {
  await user.click(await screen.findByRole('tab', { name: 'History' }))
  const table = await screen.findByRole('table', { name: 'Revisions' })
  await within(table).findByText('Install complete')
  return table
}

const yaml = (group: string) => within(screen.getByRole('group', { name: group })).getByRole('textbox')

describe('one Helm release', () => {
  it('shows the overview with notes, the values and the manifest', async () => {
    const { user, t } = await open()
    const overview = await screen.findByRole('tabpanel', { name: 'Overview' })
    for (const text of ['deployed', 'site 1.2.0', '3.0', 'Upgrade complete', 'Enjoy.']) {
      expect(within(overview).getByText(text)).toBeInTheDocument()
    }
    expect(calls(t, 'HelmRelease')).toEqual([['HelmRelease', 'c1', 'team-a', 'web', 0]])
    // History is read only once asked for.
    expect(calls(t, 'HelmHistory')).toHaveLength(0)

    await user.click(screen.getByRole('tab', { name: 'Values' }))
    expect(yaml('User values')).toHaveValue('replicas: 2\n')
    expect(yaml('Computed values')).toHaveValue('replicas: 2\nimage: x\n')
    expect(yaml('User values')).toHaveAttribute('readonly')

    await user.click(screen.getByRole('tab', { name: 'Manifest' }))
    expect(yaml('Manifest')).toHaveValue('kind: Deployment\n')
    expect(screen.getByText('Secret values are masked.')).toBeInTheDocument()
  })

  it('says when there are no notes or app version, reloads on Refresh and goes back', async () => {
    const { user, t } = await open({ HelmRelease: async () => ({ ...detail, notes: '', appVersion: '' }) })
    expect(await screen.findByText('No notes.')).toBeInTheDocument()
    expect(screen.getByText('App version').nextSibling).toHaveTextContent('-')
    await user.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(calls(t, 'HelmRelease')).toHaveLength(2))
    await user.click(screen.getByRole('button', { name: 'Releases' }))
    expect(await screen.findByRole('table', { name: 'Helm releases' })).toBeInTheDocument()
  })

  it('shows that the release is loading, then why it cannot be read', async () => {
    let fail!: (reason: unknown) => void
    await open({ HelmRelease: () => new Promise((_, reject) => (fail = reject)) })
    expect(await screen.findByText('Loading release…')).toBeInTheDocument()
    await act(async () => fail(JSON.stringify({ code: 'forbidden', message: 'secrets are forbidden' })))
    expect(screen.getByRole('alert')).toHaveTextContent('secrets are forbidden')
    expect(screen.queryByText('Loading release…')).not.toBeInTheDocument()
    expect(screen.queryByRole('tab')).not.toBeInTheDocument()
  })

  it('compares revisions: an older one with the latest, the latest with the one before', async () => {
    const { user, t } = await open({ HelmDiffRevisions: async () => diff })
    const table = await history(user)
    const [latest, old] = within(table).getAllByRole('row').slice(1)
    expect(within(latest).getByText('deployed')).toBeInTheDocument()
    expect(within(old).getByText('site 1.1.0')).toBeInTheDocument()
    expect(within(latest).queryByRole('button', { name: /Roll back/ })).not.toBeInTheDocument()
    expect(calls(t, 'HelmHistory')).toEqual([['HelmHistory', 'c1', 'team-a', 'web']])

    for (const name of ['Diff revision 1', 'Diff revision 2']) {
      await user.click(screen.getByRole('button', { name }))
      const dialog = await screen.findByRole('dialog', { name: 'web: revision 1 to 2' })
      const values = await within(dialog).findByRole('group', { name: 'Values diff' })
      expect(within(values).getByTestId('diff-original')).toHaveTextContent('replicas: 1')
      expect(within(values).getByTestId('diff-modified')).toHaveTextContent('replicas: 2')
      expect(within(dialog).getByRole('group', { name: 'Diff of ConfigMap cfg' })).toHaveTextContent('a: 1')
      await user.click(within(dialog).getByRole('button', { name: /kept \(resource-policy\)/ }))
      expect(within(dialog).getByRole('group', { name: 'Diff of Secret key' })).toHaveTextContent('b: 2')
      await user.keyboard('{Escape}')
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    }
    expect(calls(t, 'HelmDiffRevisions')).toEqual([
      ['HelmDiffRevisions', 'c1', 'team-a', 'web', 1, 2],
      ['HelmDiffRevisions', 'c1', 'team-a', 'web', 1, 2],
    ])
  })

  it('offers no diff or rollback for a single revision', async () => {
    const { user } = await open({ HelmHistory: async () => [revisions[0]] })
    await user.click(await screen.findByRole('tab', { name: 'History' }))
    const table = await screen.findByRole('table', { name: 'Revisions' })
    await within(table).findByText('Upgrade complete')
    expect(within(table).queryByRole('button')).not.toBeInTheDocument()
  })

  it('shows why a diff or the history cannot be read', async () => {
    const { user } = await open({
      HelmDiffRevisions: async () => {
        throw JSON.stringify({ code: 'notFound', message: 'revision 1 was pruned' })
      },
    })
    await history(user)
    await user.click(screen.getByRole('button', { name: 'Diff revision 1' }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('revision 1 was pruned')
  })

  it('shows why the history cannot be read', async () => {
    const { user } = await open({
      HelmHistory: async () => {
        throw JSON.stringify({ code: 'internal', message: 'history unavailable' })
      },
    })
    await user.click(await screen.findByRole('tab', { name: 'History' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('history unavailable')
  })

  it('rolls back from the history without a typed name outside production', async () => {
    const { user, t, dock } = await open()
    await history(user)
    await user.click(screen.getByRole('button', { name: 'Roll back to revision 1' }))
    const dialog = await screen.findByRole('dialog', { name: 'Roll back web to revision 1' })
    expect(within(dialog).queryByRole('textbox')).not.toBeInTheDocument()
    expect(within(dialog).queryByRole('checkbox')).not.toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Roll back' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(calls(t, 'HelmRollback')).toEqual([['HelmRollback', 'c1', 'team-a', 'web', 1, { confirm: '' }]])
    expect(dock.getState().tabs.map((x) => x.title)).toEqual(['rollback web'])
  })

  it('uninstalls on production only once the release name is typed', async () => {
    const { user, t, dock } = await open({}, { production: true, readOnly: false })
    await user.click(await screen.findByRole('button', { name: 'Uninstall…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Uninstall web' })
    const confirm = within(dialog).getByRole('button', { name: 'Uninstall' })
    const typed = within(dialog).getByRole('textbox', { name: 'Type web to confirm' })
    await user.type(typed, 'we')
    expect(confirm).toBeDisabled()
    await user.type(typed, 'b')
    await user.click(within(dialog).getByRole('checkbox', { name: 'Keep the release history' }))
    await user.click(confirm)
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(calls(t, 'HelmUninstall')).toEqual([['HelmUninstall', 'c1', 'team-a', 'web', { keepHistory: true, confirm: 'web' }]])
    expect(dock.getState().tabs.map((x) => x.title)).toEqual(['uninstall web'])
  })
})
