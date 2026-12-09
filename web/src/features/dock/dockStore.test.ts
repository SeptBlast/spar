import { describe, expect, it, vi } from 'vitest'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { clusterInfo } from '@/test/spar'
import { createMemoryTransport, type MemoryHandlers } from '@/transport/memory'
import type { ClusterInfo } from '@/transport/types'
import { createDockStore, type OpenTarget } from './dockStore'

const TARGET: OpenTarget = {
  cluster: 'c1',
  namespace: 'ml',
  pod: 'web-0',
  container: 'app',
  containers: [
    { name: 'init-db', kind: 'init' },
    { name: 'app', kind: 'main' },
  ],
}

async function setup(handlers: MemoryHandlers = {}, opts: { connect?: boolean; info?: Partial<ClusterInfo> } = {}) {
  let n = 0
  const t = createMemoryTransport({
    ListClusters: async () => [clusterInfo('c1', opts.info)],
    ConnectCluster: async () => {},
    OpenLogs: async () => `s${++n}`,
    OpenExec: async () => `s${++n}`,
    CloseSession: async () => {},
    SessionInput: async () => {},
    SessionResize: async () => {},
    ...handlers,
  })
  const clusters = createClusterStore(t)
  await clusters.getState().start()
  if (opts.connect !== false) await clusters.getState().connect('c1')
  const dock = createDockStore(t, clusters)
  const calls = (m: string) => t.calls.filter((c) => c[0] === m)
  return { t, clusters, dock, calls }
}

describe('dockStore', () => {
  it('dockStore closing tab closes session', async () => {
    const { dock, calls } = await setup()
    const id = await dock.getState().openLogs(TARGET)
    const tab = dock.getState().tabs.find((x) => x.id === id)!
    expect(tab).toMatchObject({ kind: 'logs', cluster: 'c1', sessionId: 's1', container: 'app', title: 'web-0/app' })
    expect(tab.ref).toEqual({ cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'pods' }, namespace: 'ml', name: 'web-0' })
    expect(dock.getState().open).toBe(true)
    expect(dock.getState().active).toBe(id)

    dock.getState().close(id)
    expect(dock.getState().tabs).toEqual([])
    expect(calls('CloseSession')).toEqual([['CloseSession', 's1']])
  })

  it('opens logs following with the tab options and exec with the default shell', async () => {
    const { dock, calls } = await setup()
    await dock.getState().openLogs(TARGET)
    expect(calls('OpenLogs')[0][1]).toMatchObject({
      cluster: 'c1',
      namespace: 'ml',
      pod: 'web-0',
      container: 'app',
      follow: true,
      previous: false,
      timestamps: false,
    })
    const ex = await dock.getState().openExec(TARGET)
    expect(calls('OpenExec')[0][1]).toEqual({ cluster: 'c1', namespace: 'ml', pod: 'web-0', container: 'app', command: [] })
    expect(dock.getState().tabs.find((x) => x.id === ex)?.kind).toBe('exec')

    // A custom command is sent, named in the tab, and kept for Reconnect and the saved layout.
    const cx = await dock.getState().openExec({ ...TARGET, command: ['/busybox/sh'] })
    expect(calls('OpenExec')[1][1]).toMatchObject({ command: ['/busybox/sh'] })
    expect(dock.getState().tabs.find((x) => x.id === cx)?.title).toBe('web-0/app $ /busybox/sh')
    expect(dock.getState().serialize().tabs.find((x) => x.id === cx)?.command).toEqual(['/busybox/sh'])
  })

  it('never opens a session on a cluster that is not usable', async () => {
    const { dock, calls } = await setup({}, { connect: false, info: { state: 'disconnected' } })
    const id = await dock.getState().openLogs(TARGET)
    expect(calls('OpenLogs')).toEqual([])
    expect(calls('ConnectCluster')).toEqual([])
    const tab = dock.getState().tabs.find((x) => x.id === id)!
    expect(tab.sessionId).toBeNull()
    expect(tab.error?.code).toBe('unreachable')
  })

  it('refuses exec on a read-only cluster without calling the backend', async () => {
    const { dock, calls } = await setup({}, { info: { tags: { production: false, readOnly: true } } })
    const id = await dock.getState().openExec(TARGET)
    expect(calls('OpenExec')).toEqual([])
    expect(dock.getState().tabs.find((x) => x.id === id)?.error).toEqual({ code: 'forbidden', message: 'Cluster is read-only' })
  })

  it('records an open failure on the tab', async () => {
    const { dock } = await setup({
      OpenLogs: async () => {
        throw JSON.stringify({ code: 'invalid', message: 'container "app" is waiting to start' })
      },
    })
    const id = await dock.getState().openLogs(TARGET)
    const tab = dock.getState().tabs.find((x) => x.id === id)!
    expect(tab.status).toBe('ended')
    expect(tab.error).toEqual({ code: 'invalid', message: 'container "app" is waiting to start' })
  })

  it('delivers data that arrives before OpenLogs resolves', async () => {
    let release!: () => void
    const gate = new Promise<void>((r) => (release = r))
    const { t, dock } = await setup({
      OpenLogs: async () => {
        await gate
        return 's9'
      },
    })
    const p = dock.getState().openLogs(TARGET)
    t.emit({ type: 'session-data', sessionId: 's9', lines: ['early'] })
    release()
    const id = await p
    const seen: string[] = []
    dock.getState().subscribeData(id, (c) => seen.push(...(c?.lines ?? [])))
    t.emit({ type: 'session-data', sessionId: 's9', lines: ['late'] })
    expect(dock.getState().logs(id).toArray()).toEqual(['early', 'late'])
    expect(seen).toEqual(['late'])
  })

  it('closes a session that resolves after its tab was closed', async () => {
    let release!: () => void
    const gate = new Promise<void>((r) => (release = r))
    const { dock, calls } = await setup({
      OpenExec: async () => {
        await gate
        return 's7'
      },
    })
    const p = dock.getState().openExec(TARGET)
    const id = dock.getState().tabs[0].id
    dock.getState().close(id)
    release()
    await p
    await vi.waitFor(() => expect(calls('CloseSession')).toEqual([['CloseSession', 's7']]))
  })

  it('exec input and resize go to the live session', async () => {
    const { dock, calls } = await setup()
    const id = await dock.getState().openExec(TARGET)
    dock.getState().input(id, 'ls\r')
    dock.getState().resize(id, 120, 40)
    expect(calls('SessionInput')).toEqual([['SessionInput', 's1', 'ls\r']])
    expect(calls('SessionResize')).toEqual([['SessionResize', 's1', 120, 40]])
  })

  it('drops events of a closed session', async () => {
    const { t, dock } = await setup()
    const id = await dock.getState().openLogs(TARGET)
    await dock.getState().restartLogs(id, { previous: true })
    t.emit({ type: 'session-data', sessionId: 's1', lines: ['stale'] })
    t.emit({ type: 'session-data', sessionId: 's2', lines: ['fresh'] })
    expect(dock.getState().logs(id).toArray()).toEqual(['fresh'])
  })

  it('session-closed marks the tab ended with its error', async () => {
    const { t, dock } = await setup()
    const id = await dock.getState().openLogs(TARGET)
    t.emit({ type: 'session-closed', sessionId: 's1', error: { code: 'invalid', message: 'not started' } })
    const tab = dock.getState().tabs.find((x) => x.id === id)!
    expect(tab.status).toBe('ended')
    expect(tab.error).toEqual({ code: 'invalid', message: 'not started' })
  })

  it('restartLogs closes the old stream and reopens with the new options', async () => {
    const { dock, calls } = await setup()
    const id = await dock.getState().openLogs(TARGET)
    await dock.getState().restartLogs(id, { previous: true, container: 'init-db' })
    expect(calls('CloseSession')).toEqual([['CloseSession', 's1']])
    expect(calls('OpenLogs')[1][1]).toMatchObject({ container: 'init-db', previous: true })
    expect(dock.getState().tabs[0]).toMatchObject({ sessionId: 's2', container: 'init-db', previous: true, title: 'web-0/init-db' })
  })

  it('serialises height, open state and tabs without sessions; hydrated tabs wait for Reconnect', async () => {
    const { dock } = await setup()
    await dock.getState().openLogs(TARGET)
    dock.getState().setHeight(300)
    const snap = JSON.parse(JSON.stringify(dock.getState().serialize()))
    expect(snap.height).toBe(300)
    expect(snap.open).toBe(true)
    expect(snap.tabs[0]).not.toHaveProperty('sessionId')

    const { dock: dock2, calls: calls2 } = await setup()
    dock2.getState().hydrate(snap)
    const tab = dock2.getState().tabs[0]
    expect(tab).toMatchObject({ sessionId: null, status: 'idle', container: 'app' })
    expect(calls2('OpenLogs')).toEqual([])
    await dock2.getState().reconnect(tab.id)
    expect(dock2.getState().tabs[0].sessionId).toBe('s1')
    expect(calls2('OpenLogs')).toHaveLength(1)
  })

  it('clamps the dock height', async () => {
    const { dock } = await setup()
    dock.getState().setHeight(10)
    expect(dock.getState().height).toBe(120)
  })

  it('toggle flips the dock open state', async () => {
    const { dock } = await setup()
    const before = dock.getState().open
    dock.getState().toggle()
    expect(dock.getState().open).toBe(!before)
  })
})
