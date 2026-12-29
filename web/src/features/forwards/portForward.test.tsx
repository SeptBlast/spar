import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { useActionRequest } from '@/features/actions/actionStore'
import { READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import { WorkloadActionHost } from '@/features/actions/WorkloadActionHost'
import { Dock } from '@/features/dock/Dock'
import { useSavedRevision } from '@/features/forwards/forwardStore'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers, MemoryTransport } from '@/transport/memory'
import type { ClusterInfo, ObjectRef, PortForward, SavedForward } from '@/transport/types'

const POD: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'pods' }, namespace: 'ml', name: 'api-1' }
const SERVICE: ObjectRef = { ...POD, gvr: { group: '', version: 'v1', resource: 'services' }, name: 'api' }

beforeEach(() => useActionRequest.setState({ request: null }))

const forward = (over: Partial<PortForward> = {}): PortForward => ({
  id: 'f1',
  cluster: 'c1',
  namespace: 'ml',
  kind: 'Service',
  name: 'api',
  port: 'http',
  localPort: 5000,
  address: '127.0.0.1:5000',
  pod: 'api-1',
  podPort: 8080,
  state: 'active',
  ...over,
})

const saved = (over: Partial<SavedForward> = {}): SavedForward => ({
  id: 's1',
  cluster: 'c1',
  file: '/k',
  context: 'c1',
  namespace: 'ml',
  kind: 'Service',
  name: 'web',
  port: '80',
  localPort: 8080,
  ...over,
})

async function render(handlers: MemoryHandlers, tags: Partial<ClusterInfo['tags']> = {}, connect = true) {
  let transport: MemoryTransport | undefined
  const object = async (ref: ObjectRef) => {
    transport!.emit({
      type: 'object',
      subId: 'o',
      object:
        ref.gvr.resource === 'pods'
          ? { spec: { containers: [{ name: 'app', ports: [{ name: 'http', containerPort: 8080 }, { containerPort: 53, protocol: 'UDP' }] }] } }
          : { spec: { ports: [{ port: 80, targetPort: 'http' }, { name: 'admin', port: 9000 }] } },
    })
    return 'o'
  }
  const r = await renderWithSpar(
    <>
      <WorkloadActionHost />
      <Dock />
    </>,
    {
      ListClusters: async () => [
        clusterInfo('c1', { state: connect ? 'ready' : 'disconnected', tags: { production: false, readOnly: false, ...tags } }),
      ],
      SubscribeObject: object,
      Unsubscribe: async () => {},
      ListPortForwards: async () => [],
      ListSavedForwards: async () => [],
      StartPortForward: async () => forward(),
      SaveForward: async () => saved(),
      ...handlers,
    },
  )
  transport = r.t
  if (connect) await act(() => r.clusters.getState().connect('c1'))
  return r
}

const callsOf = (t: MemoryTransport, m: string) => t.calls.filter((c) => c[0] === m).map((c) => c.slice(1))

describe('port forward dialog', () => {
  it('starts and saves a forward to a declared container port, with an automatic local port', async () => {
    const r = await render({})
    act(() => useActionRequest.getState().open('forward', [POD]))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByRole('radio', { name: 'app: http 8080' })).toBeChecked()
    expect(within(dialog).getAllByRole('radio')).toHaveLength(1)
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'Save this forward' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Forward' }))

    const req = { cluster: 'c1', namespace: 'ml', kind: 'Pod', name: 'api-1', port: 'http', localPort: 0 }
    expect(callsOf(r.t, 'StartPortForward')).toEqual([[req]])
    expect(callsOf(r.t, 'SaveForward')).toEqual([[req]])
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByRole('tab', { name: 'Port forwards' })).toHaveAttribute('aria-selected', 'true')
  })

  it('forwards a chosen Service port and shows why it failed', async () => {
    const r = await render({
      StartPortForward: async () => {
        throw JSON.stringify({ code: 'conflict', message: 'local port 9000 is already in use' })
      },
    })
    act(() => useActionRequest.getState().open('forward', [SERVICE]))
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(await within(dialog).findByRole('radio', { name: 'admin 9000 → 9000' }))
    await userEvent.type(within(dialog).getByRole('spinbutton', { name: 'Local port' }), '9000')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Forward' }))

    expect(callsOf(r.t, 'StartPortForward')).toEqual([
      [{ cluster: 'c1', namespace: 'ml', kind: 'Service', name: 'api', port: 'admin', localPort: 9000 }],
    ])
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('already in use')
    expect(callsOf(r.t, 'SaveForward')).toEqual([])
  })

  it('preselects the port it was opened for', async () => {
    await render({})
    act(() => useActionRequest.getState().open('forward', [SERVICE], 'admin'))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByRole('radio', { name: 'admin 9000 → 9000' })).toBeChecked()
  })

  it('cannot start on a read-only cluster', async () => {
    await render({}, { readOnly: true })
    act(() => useActionRequest.getState().open('forward', [POD]))
    const button = within(await screen.findByRole('dialog')).getByRole('button', { name: 'Forward' })
    expect(button).toBeDisabled()
    expect(button.parentElement).toHaveAttribute('title', READ_ONLY_TOOLTIP)
  })
})

describe('port forwards tab', () => {
  const show = async (r: Awaited<ReturnType<typeof render>>) => {
    act(() => r.dock.getState().showForwards())
    return screen.findByRole('region', { name: 'Active port forwards' })
  }

  it('follows events and opens only the loopback address', async () => {
    const r = await render({
      ListPortForwards: async () => [forward()],
      StopPortForward: async () => {},
    })
    const active = await show(r)
    expect(await within(active).findByText('127.0.0.1:5000')).toBeInTheDocument()

    act(() => r.t.emit({ type: 'port-forward', forward: forward({ state: 'reconnecting', reason: 'pod api-1 was replaced' }) }))
    expect(within(active).getByText('reconnecting: pod api-1 was replaced')).toBeInTheDocument()
    await userEvent.click(within(active).getByRole('button', { name: 'Open 127.0.0.1:5000 in browser' }))
    expect(r.t.opened).toEqual(['http://127.0.0.1:5000'])
    await userEvent.click(within(active).getByRole('button', { name: 'Stop ml/service/api:http' }))
    expect(callsOf(r.t, 'StopPortForward')).toEqual([['f1']])
    act(() => r.t.emit({ type: 'port-forward', forward: forward({ state: 'stopped' }) }))
    expect(within(active).queryByText('127.0.0.1:5000')).toBeNull()
  })

  it('offers Save for another local port of a saved target', async () => {
    const r = await render({
      ListPortForwards: async () => [forward({ id: 'f2', localPort: 5001, address: '127.0.0.1:5001' })],
      ListSavedForwards: async () => [saved({ name: 'api', port: 'http', localPort: 5000 })],
    })
    await show(r)
    expect(await screen.findByRole('button', { name: 'Save ml/service/api:http' })).toBeEnabled()
  })

  it('drops the saved-list error once the list reads again', async () => {
    let broken = true
    const r = await render({
      ListSavedForwards: async () => {
        if (broken) throw JSON.stringify({ code: 'invalid', message: 'forwards.json is not valid JSON' })
        return []
      },
    })
    await show(r)
    expect(await screen.findByRole('alert')).toHaveTextContent('forwards.json')
    broken = false
    act(() => useSavedRevision.getState().bump())
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  })

  it('reads saved forwards again when a cluster id moves to another kubeconfig file', async () => {
    let file = '/a'
    const r = await render({
      ListClusters: async () => [clusterInfo('c1', { file })],
      ListSavedForwards: async () => [saved({ file, cluster: 'c1' })],
    })
    await show(r)
    expect(await screen.findByTitle(/\/a/)).toBeInTheDocument()
    file = '/b'
    await act(() => r.clusters.getState().refresh())
    expect(await screen.findByTitle(/\/b/)).toBeInTheDocument()
  })

  it('starts a saved forward only when clicked, and deletes it', async () => {
    let list = [saved()]
    const r = await render({
      ListSavedForwards: async () => list,
      StartSavedForward: async () => forward(),
      DeleteSavedForward: async () => {
        list = []
      },
    })
    await show(r)
    const region = screen.getByRole('region', { name: 'Saved port forwards' })
    const start = await within(region).findByRole('button', { name: 'Start ml/service/web:80' })
    expect(callsOf(r.t, 'StartSavedForward')).toEqual([])
    await userEvent.click(start)
    expect(callsOf(r.t, 'StartSavedForward')).toEqual([['s1']])
    await userEvent.click(within(region).getByRole('button', { name: 'Delete saved ml/service/web:80' }))
    expect(await within(region).findByText(/Nothing saved/)).toBeInTheDocument()
  })

  it.each([
    ['the cluster is read-only', { readOnly: true }, true, saved(), READ_ONLY_TOOLTIP],
    ['the cluster is not connected', {}, false, saved(), 'Connect the cluster first'],
    ['the context is gone', {}, true, saved({ cluster: '' }), 'Context c1 of /k is not loaded'],
  ])('does not start a saved forward when %s', async (_name, tags, connect, entry, reason) => {
    const r = await render({ ListSavedForwards: async () => [entry] }, tags, connect)
    await show(r)
    const start = await screen.findByRole('button', { name: 'Start ml/service/web:80' })
    expect(start).toBeDisabled()
    expect(start.parentElement).toHaveAttribute('title', reason)
  })
})
