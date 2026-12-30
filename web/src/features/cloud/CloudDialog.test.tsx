import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { CloudCluster, CloudDiscoverRequest, CloudDiscovery } from '@/transport/types'
import { CloudDialog } from './CloudDialog'

const cluster = (name: string, over: Partial<CloudCluster> = {}): CloudCluster => ({
  key: `eks|work|${name}`,
  id: `arn:${name}`,
  provider: 'eks',
  name,
  scope: 'work',
  location: 'ap-south-1',
  context: `arn:${name}`,
  server: 'https://x.eks.amazonaws.com',
  state: 'new',
  ...over,
})

const found = (clusters: CloudCluster[], over: Partial<CloudDiscovery> = {}): CloudDiscovery => ({
  provider: 'eks',
  scope: 'work',
  region: 'ap-south-1',
  clusters,
  stale: [],
  warnings: [],
  ...over,
})

const cloudCalls = (calls: unknown[][]) => calls.filter(([m]) => String(m).startsWith('Cloud'))

describe('CloudDialog', () => {
  it('runs nothing until a button is pressed, on any tab', async () => {
    const user = userEvent.setup()
    const { t, unmount } = await renderWithSpar(<CloudDialog onClose={() => {}} />)
    await user.click(screen.getByRole('tab', { name: 'Google Cloud (GKE)' }))
    await user.click(screen.getByRole('tab', { name: 'Azure (AKS)' }))
    await user.click(screen.getByRole('tab', { name: 'AWS (EKS)' }))
    unmount()
    expect(cloudCalls(t.calls)).toEqual([])
  })

  it('lists profiles, searches each with each region and adds the ticked clusters', async () => {
    const user = userEvent.setup()
    const { t } = await renderWithSpar(<CloudDialog onClose={() => {}} />, {
      CloudScopes: async () => ({
        items: [
          { value: 'work', label: 'work', default: true },
          { value: 'home', label: 'home', default: false },
        ],
        warnings: [],
      }),
      CloudDiscover: async (req: CloudDiscoverRequest) =>
        req.scope === 'work'
          ? found([cluster('uat'), cluster('old', { state: 'added' }), cluster('legacy', { unsupported: 'uses local accounts' })], {
              warnings: ['careful'],
            })
          : Promise.reject(new SparError('auth_expired', 'aws eks list-clusters failed: SSO session expired')),
      CloudAdd: async () => ({
        added: [{ key: 'eks|work|uat', context: 'arn:uat', path: '/p', updated: false }],
        failed: [{ key: 'eks|work|old', error: 'boom' }],
      }),
    })
    await user.click(screen.getByRole('button', { name: 'List profiles' }))
    expect(screen.getByRole('checkbox', { name: /work/ })).toBeChecked()
    await user.click(screen.getByRole('checkbox', { name: 'home' }))
    await user.click(screen.getByRole('checkbox', { name: 'us-east-1' }))
    await user.click(screen.getByRole('button', { name: 'Discover' }))

    const requests = () => t.calls.filter(([m]) => m === 'CloudDiscover').map(([, r]) => r as CloudDiscoverRequest)
    await waitFor(() => expect(requests()).toHaveLength(4))
    expect(requests().map((r) => [r.provider, r.scope, r.region])).toEqual([
      ['eks', 'work', ''],
      ['eks', 'work', 'us-east-1'],
      ['eks', 'home', ''],
      ['eks', 'home', 'us-east-1'],
    ])
    expect(new Set(requests().map((r) => r.id)).size).toBe(4)

    const results = screen.getByRole('region', { name: 'Discovered clusters' })
    // The two searches of "work" returned the same clusters: listed once.
    expect(within(results).getAllByRole('checkbox', { name: /uat/ })).toHaveLength(1)
    expect(within(results).getByRole('checkbox', { name: /legacy/ })).toBeDisabled()
    expect(screen.getByRole('alert')).toHaveTextContent('work: careful')
    expect(screen.getByRole('alert')).toHaveTextContent('home: aws eks list-clusters failed: SSO session expired')
    expect(within(results).getByRole('button', { name: 'Add selected (0)' })).toBeDisabled()

    await user.click(within(results).getByRole('checkbox', { name: 'Select all' }))
    await user.click(within(results).getByRole('checkbox', { name: /old/ }))
    await user.click(within(results).getByRole('button', { name: 'Add selected (2)' }))
    expect(t.calls.find(([m]) => m === 'CloudAdd')?.[1]).toMatchObject({ keys: ['eks|work|uat', 'eks|work|old'] })
    expect(await screen.findByText(/Added or updated 1 of 2/)).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent('old: boom')
    expect(t.calls.some(([m]) => m === 'ConnectCluster')).toBe(false)
  })

  it('stops after a missing CLI and shows its install hint', async () => {
    const user = userEvent.setup()
    const { t } = await renderWithSpar(<CloudDialog onClose={() => {}} />, {
      CloudDiscover: async () => {
        throw new SparError('unavailable', 'the aws command was not found on PATH: Install the AWS CLI')
      },
    })
    await user.click(screen.getByRole('checkbox', { name: 'us-east-1' }))
    await user.click(screen.getByRole('button', { name: 'Discover' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Install the AWS CLI')
    expect(cloudCalls(t.calls)).toHaveLength(1)
  })

  it('cancels the running search, on Cancel and on close', async () => {
    const user = userEvent.setup()
    let fail: (e: Error) => void = () => {}
    const hang = () => new Promise<CloudDiscovery>((_, reject) => (fail = reject))
    const { t, unmount } = await renderWithSpar(<CloudDialog onClose={() => {}} />, {
      CloudDiscover: hang,
      CloudCancel: async () => fail(new SparError('conflict', 'cancelled: aws')),
    })
    await user.click(screen.getByRole('checkbox', { name: 'us-east-1' }))
    await user.click(screen.getByRole('button', { name: 'Discover' }))
    expect(screen.getByRole('status')).toHaveTextContent('Searching 1 of 2')
    expect(screen.getByRole('tab', { name: 'Azure (AKS)' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Cancelled.')
    const id = (t.calls.find(([m]) => m === 'CloudDiscover')![1] as CloudDiscoverRequest).id
    expect(t.calls).toContainEqual(['CloudCancel', id])
    expect(t.calls.filter(([m]) => m === 'CloudDiscover')).toHaveLength(1)

    await user.click(screen.getByRole('button', { name: 'Discover' }))
    unmount()
    await act(async () => {})
    expect(t.calls.filter(([m]) => m === 'CloudCancel')).toHaveLength(2)
  })

  it('offers removal of contexts no longer found, and only on click', async () => {
    const user = userEvent.setup()
    const remove = vi.fn(async () => {})
    await renderWithSpar(<CloudDialog onClose={() => {}} />, {
      CloudDiscover: async () => found([], { stale: [{ path: '/s/eks.yaml', context: 'arn:gone' }] }),
      DeleteContext: remove,
    })
    await user.click(screen.getByRole('button', { name: 'Discover' }))
    expect(await screen.findByText('No clusters found.')).toBeInTheDocument()
    expect(remove).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Remove context arn:gone' }))
    expect(remove).toHaveBeenCalledWith('/s/eks.yaml', 'arn:gone')
    expect(screen.queryByText('arn:gone')).toBeNull()
  })

  it('shows errors from listing, adding and removing', async () => {
    const user = userEvent.setup()
    await renderWithSpar(<CloudDialog onClose={() => {}} />, {
      CloudScopes: async () => {
        throw new SparError('internal', 'az account list failed: nope')
      },
      CloudDiscover: async () => found([cluster('uat')], { stale: [{ path: '/s', context: 'gone' }] }),
      CloudAdd: async () => {
        throw new SparError('conflict', 'eks.yaml is not a valid kubeconfig')
      },
      DeleteContext: async () => {
        throw new SparError('forbidden', 'not a source')
      },
    })
    await user.click(screen.getByRole('tab', { name: 'Azure (AKS)' }))
    await user.click(screen.getByRole('button', { name: 'List subscriptions' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('az account list failed: nope')
    await user.click(screen.getByRole('button', { name: 'Discover' }))
    await user.click(await screen.findByRole('checkbox', { name: /uat/ }))
    await user.click(screen.getByRole('button', { name: 'Add selected (1)' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('not a valid kubeconfig')
    await user.click(screen.getByRole('button', { name: 'Remove context gone' }))
    expect(screen.getByRole('alert')).toHaveTextContent('not a source')
  })

  it('leaves profile changes and duplicates out of Select all', async () => {
    const user = userEvent.setup()
    const { t } = await renderWithSpar(<CloudDialog onClose={() => {}} />, {
      CloudDiscover: async () =>
        found([
          cluster('uat'),
          cluster('switch', { state: 'changed', credentialChange: true, changes: ['currently uses profile work, will use admin'] }),
          cluster('moved', { state: 'changed', changes: ['the CA certificate changes'] }),
          cluster('twin', { key: 'eks|a|twin' }),
          cluster('twin', { key: 'eks|b|twin' }),
        ]),
      CloudAdd: async () => {
        throw new SparError('forbidden', 'cancelled by user')
      },
    })
    await user.click(screen.getByRole('button', { name: 'Discover' }))
    expect(await screen.findByText('currently uses profile work, will use admin')).toBeInTheDocument()
    expect(screen.getByText('the CA certificate changes')).toBeInTheDocument()
    expect(screen.getAllByText('Found more than once: pick one.')).toHaveLength(2)
    await user.click(screen.getByRole('checkbox', { name: 'Select all' }))
    expect(screen.getByRole('checkbox', { name: 'Select all' })).toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Add selected (2)' }))
    expect(t.calls.find(([m]) => m === 'CloudAdd')?.[1]).toMatchObject({ keys: ['eks|work|uat', 'eks|work|moved'] })
    // Declining the native dialog is not an error.
    expect(await screen.findByText('Nothing was added.')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('offers newer, GovCloud and China regions and takes a typed one', async () => {
    const user = userEvent.setup()
    const { t } = await renderWithSpar(<CloudDialog onClose={() => {}} />, { CloudDiscover: async () => found([]) })
    for (const r of ['ca-west-1', 'mx-central-1', 'ap-east-2', 'ap-southeast-5', 'ap-southeast-7', 'us-gov-west-1', 'cn-north-1'])
      expect(screen.getByRole('checkbox', { name: r })).toBeInTheDocument()
    await user.click(screen.getByRole('checkbox', { name: /default region/ }))
    await user.type(screen.getByRole('textbox', { name: 'Other region' }), ' xx-new-1 {Enter}')
    expect(screen.getByRole('checkbox', { name: 'xx-new-1' })).toBeChecked()
    await user.type(screen.getByRole('textbox', { name: 'Other region' }), 'xx-new-2')
    await user.click(screen.getByRole('button', { name: 'Add region' }))
    await user.click(screen.getByRole('button', { name: 'Discover' }))
    await waitFor(() =>
      expect(t.calls.filter(([m]) => m === 'CloudDiscover').map(([, r]) => (r as CloudDiscoverRequest).region)).toEqual([
        'xx-new-1',
        'xx-new-2',
      ]),
    )
  })

  it('drops the change notes of a row once it is added', async () => {
    const user = userEvent.setup()
    await renderWithSpar(<CloudDialog onClose={() => {}} />, {
      CloudDiscover: async () =>
        found([cluster('uat', { state: 'changed', credentialChange: true, changes: ['will use admin'] })]),
      CloudAdd: async () => ({
        added: [{ key: 'eks|work|uat', context: 'arn:uat', path: '/p', updated: true }],
        failed: [],
      }),
    })
    await user.click(screen.getByRole('button', { name: 'Discover' }))
    await user.click(await screen.findByRole('checkbox', { name: /uat/ }))
    await user.click(screen.getByRole('button', { name: 'Add selected (1)' }))
    expect(await screen.findByText(/already added/)).toBeInTheDocument()
    expect(screen.queryByText('will use admin')).toBeNull()
    // Nothing is left to add.
    expect(screen.getByRole('checkbox', { name: 'Select all' })).toBeDisabled()
  })

  it('ticks only what one confirmation accepts, then the next ones', async () => {
    const user = userEvent.setup()
    const all = Array.from({ length: 30 }, (_, i) => cluster(`c${i}`))
    const { t } = await renderWithSpar(<CloudDialog onClose={() => {}} />, {
      CloudDiscover: async () => found([cluster('done', { state: 'added' }), ...all]),
      CloudAdd: async (req) => ({
        added: req.keys.map((key) => ({ key, context: key, path: '/p', updated: false })),
        failed: [],
      }),
    })
    await user.click(screen.getByRole('button', { name: 'Discover' }))
    await user.click(await screen.findByRole('checkbox', { name: 'Select next 25 of 30' }))
    await user.click(screen.getByRole('button', { name: 'Add selected (25)' }))
    await user.click(await screen.findByRole('checkbox', { name: 'Select all' }))
    await user.click(screen.getByRole('button', { name: 'Add selected (5)' }))
    const sent = t.calls.filter(([m]) => m === 'CloudAdd').map(([, r]) => (r as { keys: string[] }).keys)
    expect(sent.flat()).toEqual(all.map((c) => c.key))
  })
})
