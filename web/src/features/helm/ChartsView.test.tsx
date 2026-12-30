import { act, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { calls, chartInfo, renderHelm, resetHelm } from '@/test/helm'
import type { HelmRepo } from '@/transport/types'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

beforeEach(resetHelm)

const repo = (name: string): HelmRepo => ({ name, url: `https://${name}.example`, username: '', updated: '' })

const repositories = () => screen.getByRole('region', { name: 'Repositories' })
const chartButton = () => within(screen.getByRole('list', { name: 'Charts' })).findByRole('button', { name: /local\/site/ })

describe('Helm repositories', () => {
  it('adds a repository, showing a refusal and keeping the form until it succeeds', async () => {
    const repos: HelmRepo[] = []
    let refuse = true
    const { user, t } = await renderHelm('charts', {
      HelmRepos: async () => [...repos],
      HelmAddRepo: async (spec) => {
        if (refuse) throw JSON.stringify({ code: 'invalid', message: 'not a chart repository' })
        repos.push(repo(spec.name))
      },
    })
    const add = screen.getByRole('button', { name: 'Add repository' })
    const update = screen.getByRole('button', { name: 'Update all' })
    expect(add).toBeDisabled()
    expect(update).toBeDisabled()
    await user.type(screen.getByRole('textbox', { name: 'Repository name' }), 'mine')
    expect(add).toBeDisabled()
    await user.type(screen.getByRole('textbox', { name: 'Repository URL (https://…)' }), 'https://mine.example')
    await user.type(screen.getByRole('textbox', { name: 'Username (optional)' }), 'me')
    await user.type(screen.getByLabelText('Password (optional)'), 's3cret')
    expect(screen.getByLabelText('Password (optional)')).toHaveAttribute('type', 'password')
    await user.type(screen.getByRole('textbox', { name: 'CA file (optional)' }), '/ca.pem')
    await user.click(add)

    expect(await screen.findByRole('alert')).toHaveTextContent('not a chart repository')
    expect(screen.getByRole('textbox', { name: 'Repository name' })).toHaveValue('mine')
    const spec = { name: 'mine', url: 'https://mine.example', username: 'me', password: 's3cret', caFile: '/ca.pem' }
    expect(calls(t, 'HelmAddRepo')).toEqual([['HelmAddRepo', spec]])

    refuse = false
    await user.click(screen.getByRole('button', { name: 'Add repository' }))
    expect(await within(repositories()).findByText('https://mine.example')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'Repository name' })).toHaveValue('')
    expect(screen.getByLabelText('Password (optional)')).toHaveValue('')
    expect(calls(t, 'HelmAddRepo')).toHaveLength(2)
  })

  it('updates one or all repositories and removes one, blocking other changes meanwhile', async () => {
    let repos = [repo('a'), repo('b')]
    let finish = () => {}
    const { user, t } = await renderHelm('charts', {
      HelmRepos: async () => repos,
      HelmUpdateRepos: () => new Promise<void>((resolve) => (finish = resolve)),
      HelmRemoveRepo: async (name) => {
        repos = repos.filter((r) => r.name !== name)
      },
    })
    const searches = () => calls(t, 'HelmSearchCharts').length

    await user.click(await screen.findByRole('button', { name: 'Update a' }))
    expect(screen.getByRole('status')).toHaveTextContent('Updating a…')
    for (const name of ['Update all', 'Update b', 'Remove a']) expect(screen.getByRole('button', { name })).toBeDisabled()
    const before = searches()
    await act(async () => finish())
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    // New indexes: the search runs again.
    await waitFor(() => expect(searches()).toBeGreaterThan(before))

    await user.click(screen.getByRole('button', { name: 'Update all' }))
    expect(screen.getByRole('status')).toHaveTextContent('Updating repositories…')
    await act(async () => finish())
    expect(calls(t, 'HelmUpdateRepos')).toEqual([
      ['HelmUpdateRepos', ['a']],
      ['HelmUpdateRepos', []],
    ])

    await user.click(screen.getByRole('button', { name: 'Remove a' }))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Remove a' })).not.toBeInTheDocument())
    expect(screen.getByRole('button', { name: 'Remove b' })).toBeInTheDocument()
    expect(calls(t, 'HelmRemoveRepo')).toEqual([['HelmRemoveRepo', 'a']])
  })

  it('shows why repositories cannot be read', async () => {
    await renderHelm('charts', {
      HelmRepos: async () => {
        throw JSON.stringify({ code: 'internal', message: 'repositories.yaml is corrupt' })
      },
    })
    expect(await screen.findByRole('alert')).toHaveTextContent('repositories.yaml is corrupt')
  })
})

describe('Helm charts', () => {
  it('searches the cached indexes without opening any chart', async () => {
    const { user, t } = await renderHelm('charts', {
      HelmSearchCharts: async (query) =>
        query === 'db' ? [{ repo: 'local', name: 'db', version: '9.0.0', appVersion: '', description: 'A database' }] : [],
    })
    expect(await screen.findByText('No charts. Add a repository, or update it.')).toBeInTheDocument()
    await user.type(screen.getByRole('searchbox', { name: 'Search charts' }), 'db')
    const hit = await within(screen.getByRole('list', { name: 'Charts' })).findByRole('button')
    expect(hit).toHaveTextContent('local/db 9.0.0')
    expect(hit).toHaveTextContent('A database')
    expect(calls(t, 'HelmSearchCharts').at(-1)).toEqual(['HelmSearchCharts', 'db'])
    expect(screen.queryByText('No charts. Add a repository, or update it.')).not.toBeInTheDocument()
    expect(screen.getByText('Choose a chart to see its README and values.')).toBeInTheDocument()
    expect(calls(t, 'HelmChartInfo')).toHaveLength(0)
  })

  it('shows an opened chart, fetches another version and installs the one on screen', async () => {
    const { user, t } = await renderHelm('charts', {
      HelmChartInfo: async ({ version }) =>
        version === '1.2.0' ? { ...chartInfo, version, values: 'replicas: 9\n' } : chartInfo,
    })
    await user.click(await chartButton())
    expect(await screen.findByText(/Serves pages\./)).toBeInTheDocument()
    expect(screen.getByText('A static site · app 3.1')).toBeInTheDocument()
    const versions = screen.getByRole('combobox', { name: 'Chart version' })
    expect(within(versions).getAllByRole('option').map((o) => o.textContent)).toEqual(['1.3.0', '1.2.0'])
    const values = () => within(screen.getByRole('group', { name: 'Default values' })).getByRole('textbox')
    expect(values()).toHaveValue('replicas: 1\n')
    expect(values()).toHaveAttribute('readonly')

    await user.selectOptions(versions, '1.2.0')
    await waitFor(() => expect(values()).toHaveValue('replicas: 9\n'))
    expect(calls(t, 'HelmChartInfo')).toEqual([
      ['HelmChartInfo', { chart: 'local/site', version: '' }],
      ['HelmChartInfo', { chart: 'local/site', version: '1.2.0' }],
    ])

    await user.click(screen.getByRole('button', { name: 'Install…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Install chart' })
    expect(within(dialog).getByRole('combobox', { name: 'Chart (repo/name or oci://…)' })).toHaveValue('local/site')
    expect(within(dialog).getByRole('textbox', { name: 'Version' })).toHaveValue('1.2.0')
    expect(within(dialog).getByRole('combobox', { name: 'Cluster' })).toHaveValue('c1')
    expect(within(dialog).getByRole('textbox', { name: 'YAML editor' })).toHaveValue('replicas: 9\n')
  })

  it('will not install on a read-only cluster, and says why', async () => {
    const { user, t } = await renderHelm('charts', {}, { production: false, readOnly: true })
    await user.click(await chartButton())
    await screen.findByText(/Serves pages\./)
    await user.click(screen.getByRole('button', { name: 'Install…' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByRole('textbox', { name: 'Release name' }), 'web')
    await user.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await within(dialog).findByRole('region', { name: 'Preview' })
    const install = within(dialog).getByRole('button', { name: 'Install' })
    expect(install).toBeDisabled()
    expect(install.parentElement).toHaveAttribute('title', 'Cluster is read-only')
    expect(calls(t, 'HelmInstall')).toHaveLength(0)
  })

  it('opens only oci:// references typed by hand, and copes with a bare chart', async () => {
    let answer!: (info: typeof chartInfo) => void
    const { user, t } = await renderHelm('charts', {
      HelmChartInfo: () => new Promise((resolve) => (answer = resolve)),
    })
    const open = screen.getByRole('button', { name: 'Open' })
    const ref = screen.getByRole('textbox', { name: 'OCI chart reference' })
    await user.type(ref, 'https://nope')
    expect(open).toBeDisabled()
    await user.clear(ref)
    await user.type(ref, ' oci://reg.example/charts/app ')
    await user.click(open)
    expect(await screen.findByRole('status')).toHaveTextContent('Fetching chart…')
    expect(screen.getByRole('button', { name: 'Install…' })).toBeDisabled()
    expect(calls(t, 'HelmChartInfo')).toEqual([['HelmChartInfo', { chart: 'oci://reg.example/charts/app', version: '' }]])

    await act(async () => answer({ ...chartInfo, appVersion: '', readme: '', versions: null }))
    expect(screen.getByRole('heading', { name: 'oci://reg.example/charts/app' })).toBeInTheDocument()
    expect(screen.getByText('No README.')).toBeInTheDocument()
    expect(within(screen.getByRole('combobox', { name: 'Chart version' })).getAllByRole('option')).toHaveLength(1)
    expect(screen.getByRole('button', { name: 'Install…' })).toBeEnabled()
  })

  it('shows why a chart cannot be fetched', async () => {
    const { user } = await renderHelm('charts', {
      HelmChartInfo: async () => {
        throw JSON.stringify({ code: 'unreachable', message: 'registry timed out' })
      },
    })
    await user.click(await chartButton())
    expect(await screen.findByRole('alert')).toHaveTextContent('registry timed out')
    expect(screen.getByRole('button', { name: 'Install…' })).toBeDisabled()
  })
})
