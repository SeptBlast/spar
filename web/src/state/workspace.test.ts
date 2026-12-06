import { beforeEach, describe, expect, it } from 'vitest'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { createDockStore } from '@/features/dock/dockStore'
import { useTheme } from '@/features/theme/theme'
import { createMemoryTransport } from '@/transport/memory'
import { initialPanesState, usePanes } from './panes'
import { loadWorkspace, restoreWorkspace, saveWorkspace, snapshotWorkspace, WORKSPACE_KEY } from './workspace'

const PODS = { group: '', version: 'v1', resource: 'pods' }

function memoryStorage(): Storage {
  const m = new Map<string, string>()
  return {
    get length() {
      return m.size
    },
    clear: () => m.clear(),
    getItem: (k) => m.get(k) ?? null,
    key: (i) => [...m.keys()][i] ?? null,
    removeItem: (k) => void m.delete(k),
    setItem: (k, v) => void m.set(k, String(v)),
  }
}

function dockStore() {
  const t = createMemoryTransport({ OpenLogs: async () => 's1', CloseSession: async () => {} })
  return { t, dock: createDockStore(t, createClusterStore(t)) }
}

beforeEach(() => {
  usePanes.setState(initialPanesState())
  useTheme.getState().setTheme('system')
})

describe('workspace', () => {
  it('workspace round-trips and ignores corrupt storage', () => {
    const storage = memoryStorage()
    const { dock } = dockStore()
    const p = usePanes.getState()
    p.update('pane-1', { cluster: 'c1', gvr: PODS, namespaces: ['ml'], search: 'web' })
    p.setColumnWidth(PODS, 'Name', 300)
    p.setDetailWidth(500)
    p.setDetailOpen(false)
    p.setNavExpanded('c1', 'Workloads', true)
    dock.getState().hydrate({
      open: true,
      height: 300,
      active: 'dock-a',
      tabs: [
        {
          id: 'dock-a',
          kind: 'logs',
          title: 'web-0/app',
          cluster: 'c1',
          ref: { cluster: 'c1', gvr: PODS, namespace: 'ml', name: 'web-0' },
          container: 'app',
          containers: [{ name: 'app', kind: 'main' }],
          previous: false,
          timestamps: true,
        },
      ],
    })
    useTheme.getState().setTheme('dark')
    saveWorkspace(storage, snapshotWorkspace(dock))

    // Reset everything, then restore from storage.
    usePanes.setState(initialPanesState())
    useTheme.getState().setTheme('system')
    const fresh = dockStore()
    const ws = loadWorkspace(storage)
    expect(ws).not.toBeNull()
    restoreWorkspace(ws!, fresh.dock)

    const s = usePanes.getState()
    expect(s.panes[0]).toMatchObject({ cluster: 'c1', gvr: PODS, namespaces: ['ml'], search: 'web' })
    expect(s.columnWidths['/pods']).toEqual({ Name: 300 })
    expect(s.detailWidth).toBe(500)
    expect(s.detailOpen).toBe(false)
    expect(s.navExpanded).toEqual({ c1: ['Workloads'] })
    expect(useTheme.getState().theme).toBe('dark')
    // Dock tabs come back as Reconnect placeholders: no session is opened.
    expect(fresh.dock.getState().tabs).toMatchObject([{ id: 'dock-a', status: 'idle', timestamps: true }])
    expect(fresh.dock.getState().height).toBe(300)
    expect(fresh.t.calls.some((c) => c[0] === 'OpenLogs')).toBe(false)

    const good = JSON.parse(storage.getItem(WORKSPACE_KEY) ?? 'null')
    const withPane = (p: Record<string, unknown>) => JSON.stringify({ ...good, panes: [{ ...good.panes[0], ...p }] })
    for (const bad of [
      '{not json',
      '[]',
      '{"v":1}',
      JSON.stringify({ v: 1, panes: [{ nope: 1 }] }),
      '{"v":99}',
      withPane({ gvr: 'pods' }),
      withPane({ gvr: { resource: 7 } }),
      withPane({ selection: { name: 'x' } }),
      withPane({ namespaces: 'ml' }),
      JSON.stringify({ ...good, panes: Array.from({ length: 5 }, (_, i) => ({ ...good.panes[0], id: `p${i}` })) }),
    ]) {
      storage.setItem(WORKSPACE_KEY, bad)
      expect(() => loadWorkspace(storage)).not.toThrow()
      expect(loadWorkspace(storage)).toBeNull()
    }
  })

  it('a missing storage entry loads nothing', () => {
    expect(loadWorkspace(memoryStorage())).toBeNull()
  })
})
