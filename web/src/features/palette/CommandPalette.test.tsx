import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { useHelm } from '@/features/helm/helmStore'
import { resetHelm } from '@/test/helm'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { FIRST_PANE, usePanes } from '@/state/panes'
import { CommandPalette } from './CommandPalette'

// cmdk scrolls the highlighted item into view; jsdom cannot scroll.
beforeAll(() => {
  Element.prototype.scrollIntoView = () => {}
})
afterAll(() => {
  delete (Element.prototype as Partial<Element>).scrollIntoView
})
beforeEach(resetHelm)

const release = { cluster: 'c1', namespace: 'team-a', name: 'web' }

async function open(readOnly = false, types: string[] = []) {
  const user = userEvent.setup()
  const onOpenChange = vi.fn()
  await renderWithSpar(
    <CommandPalette
      open
      onOpenChange={onOpenChange}
      onToggleDebug={() => {}}
      onOpenSettings={() => {}}
      onCompare={() => {}}
      onCompareWith={() => {}}
    />,
    {
      ListClusters: async () => [clusterInfo('c1', { tags: { production: false, readOnly } })],
      ListResourceTypes: async () =>
        types.map((kind) => ({
          gvr: { group: 'g.example.io', version: 'v1', resource: `${kind.toLowerCase()}s` },
          kind,
          namespaced: true,
          verbs: ['list', 'watch'],
          category: 'Custom Resources',
          columns: [],
        })),
    },
  )
  const run = async (name: string) => user.click(await screen.findByRole('option', { name: new RegExp(name) }))
  return { run, onOpenChange, user }
}

const pane = () => usePanes.getState().panes[0]

/** The pane on the releases view with a release open. */
const showRelease = (over = release) =>
  act(() => {
    usePanes.getState().update(FIRST_PANE, { cluster: 'c1', view: 'helm-releases' })
    useHelm.getState().select(FIRST_PANE, over)
  })

describe('CommandPalette Helm entries', () => {
  it('goes to the releases list, closing an open release', async () => {
    const { run, onOpenChange } = await open()
    act(() => useHelm.getState().select(FIRST_PANE, release))
    await run('Helm releases')
    expect(pane()).toMatchObject({ cluster: 'c1', view: 'helm-releases' })
    expect(useHelm.getState().selected[FIRST_PANE]).toBeUndefined()
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('goes to the charts view', async () => {
    const { run } = await open()
    await run('Helm charts')
    expect(pane().view).toBe('helm-charts')
  })

  it.each([
    ['Upgrade release web…', 'upgrade'],
    ['Uninstall release web…', 'uninstall'],
  ])('asks for "%s" on the release on screen', async (title, kind) => {
    const { run } = await open()
    showRelease()
    await run(title)
    expect(useHelm.getState().request).toMatchObject({ kind, release })
  })

  it('offers no release actions unless that release is on screen', async () => {
    await open()
    const actions = () => screen.queryByRole('option', { name: /release web/ })
    expect(actions()).not.toBeInTheDocument()
    showRelease({ ...release, cluster: 'other' })
    expect(actions()).not.toBeInTheDocument()
    showRelease()
    await waitFor(() => expect(screen.getAllByRole('option', { name: /release web/ })).toHaveLength(2))
    act(() => usePanes.getState().update(FIRST_PANE, { view: 'helm-charts' }))
    expect(actions()).not.toBeInTheDocument()
  })

  it('disables release actions with the reason on a read-only cluster', async () => {
    const { run, onOpenChange } = await open(true)
    showRelease()
    for (const name of [/Upgrade release web/, /Uninstall release web/]) {
      const option = await screen.findByRole('option', { name })
      expect(option).toHaveAttribute('aria-disabled', 'true')
      expect(option).toHaveTextContent('Cluster is read-only')
    }
    await run('Upgrade release web')
    expect(useHelm.getState().request).toBeNull()
    expect(onOpenChange).not.toHaveBeenCalled()
  })
})

describe('CommandPalette ranking', () => {
  const kinds = ['VolumeAttributesClass', 'FlowSchemaBlock', 'Pod', 'Lease']

  it.each([
    ['Ask', /^Ask…/],
    ['pods', /Pods?\b/],
  ])('puts the best match of "%s" first and selects it', async (query, first) => {
    const { user } = await open(false, kinds)
    act(() => usePanes.getState().update(FIRST_PANE, { cluster: 'c1' }))
    await screen.findByRole('option', { name: /VolumeAttributesClass/ })
    await user.type(screen.getByRole('combobox'), query)
    await waitFor(() => {
      const [option] = screen.getAllByRole('option')
      expect(option).toHaveTextContent(first)
      expect(option).toHaveAttribute('aria-selected', 'true')
    })
  })
})
