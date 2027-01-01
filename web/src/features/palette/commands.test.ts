import { describe, expect, it, vi } from 'vitest'
import { clusterInfo } from '@/test/spar'
import type { ObjectRef, ResourceType, Row } from '@/transport/types'
import { buildCommands, type CommandContext } from './commands'

const PODS = { group: '', version: 'v1', resource: 'pods' }
const SECRETS = { group: '', version: 'v1', resource: 'secrets' }
const POD_TYPE: ResourceType = { gvr: PODS, kind: 'Pod', namespaced: true, verbs: ['list'], category: 'Workloads', columns: [] }
const POD: ObjectRef = { cluster: 'c1', gvr: PODS, namespace: 'ml', name: 'web-0' }

function row(name: string): Row {
  return {
    key: `c1/ml/${name}`,
    uid: name,
    cluster: 'c1',
    namespace: 'ml',
    name,
    resourceVersion: '1',
    cells: [],
    status: 'ok',
    createdAt: '',
    labels: {},
  }
}

function ctx(over: Partial<CommandContext> = {}): CommandContext {
  return {
    clusters: [clusterInfo('c1'), clusterInfo('c2', { name: 'staging' })],
    types: [POD_TYPE],
    gvr: PODS,
    rows: [row('web-0'), row('web-1')],
    selection: POD,
    readOnly: false,
    theme: 'system',
    run: {
      activate: vi.fn(),
      goToType: vi.fn(),
      select: vi.fn(),
      action: vi.fn(),
      setTheme: vi.fn(),
      toggleDock: vi.fn(),
      toggleDebug: vi.fn(),
    },
    ...over,
  }
}

const byId = (cmds: ReturnType<typeof buildCommands>, id: string) => cmds.find((c) => c.id === id)

describe('buildCommands', () => {
  it('offers cloud discovery without a cluster or selection', () => {
    let opened = 0
    const base = ctx()
    const c = { ...base, clusters: [], selection: null, run: { ...base.run, cloudAccounts: () => opened++ } }
    byId(buildCommands(c), 'view:cloud-accounts')?.run()
    expect(opened).toBe(1)
  })

  it('buildCommands disables mutations on read-only', () => {
    const cmds = buildCommands(ctx({ readOnly: true }))
    for (const id of ['action:shell', 'action:delete']) expect(byId(cmds, id)?.disabled).toBe('Cluster is read-only')
    // Reading stays available; Edit opens the YAML read-only.
    expect(byId(cmds, 'action:logs')?.disabled).toBeUndefined()
    expect(byId(cmds, 'action:edit')?.disabled).toBeUndefined()
  })

  it('offers Diagnose for the selection, on read-only clusters too', () => {
    const c = ctx({ readOnly: true })
    const diagnose = byId(buildCommands(c), 'action:diagnose')!
    expect(diagnose.title).toBe(`Diagnose ${POD.name}`)
    expect(diagnose.disabled).toBeUndefined()
    diagnose.run()
    expect(c.run.action).toHaveBeenCalledWith('diagnose')
  })

  it('buildCommands includes object jump entries', () => {
    const c = ctx()
    const cmds = buildCommands(c)
    const jump = byId(cmds, 'object:c1/ml/web-1')!
    expect(jump).toMatchObject({ group: 'Objects', title: 'web-1' })
    expect(jump.keywords).toContain('ml')
    jump.run()
    expect(c.run.select).toHaveBeenCalledWith({ cluster: 'c1', gvr: PODS, namespace: 'ml', name: 'web-1' })
  })

  it('has cluster, resource type, theme and shortcut entries', () => {
    const c = ctx()
    const cmds = buildCommands(c)
    byId(cmds, 'cluster:c2')!.run()
    expect(c.run.activate).toHaveBeenCalledWith('c2')
    expect(byId(cmds, 'cluster:c2')!.title).toBe('staging')
    byId(cmds, 'type:/pods')!.run()
    expect(c.run.goToType).toHaveBeenCalledWith(PODS)
    expect(byId(cmds, 'action:logs')!.shortcut).toBe('L')
    byId(cmds, 'theme:dark')!.run()
    expect(c.run.setTheme).toHaveBeenCalledWith('dark')
  })

  it('offers pod actions only for pods and reveal only for secrets', () => {
    const secret = buildCommands(ctx({ selection: { ...POD, gvr: SECRETS } }))
    expect(byId(secret, 'action:logs')).toBeUndefined()
    expect(byId(secret, 'action:reveal')).toBeDefined()
    expect(byId(buildCommands(ctx()), 'action:reveal')).toBeUndefined()
    expect(buildCommands(ctx({ selection: null })).some((x) => x.id.startsWith('action:'))).toBe(false)
  })

  it('offers the workload actions of the selection, disabled on read-only', () => {
    const node: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'nodes' }, namespace: '', name: 'n1' }
    const c = ctx({ selection: node })
    const workload = vi.fn()
    c.run.workload = workload
    const cmds = buildCommands(c)
    expect(byId(cmds, 'action:drain')).toMatchObject({ title: 'Drain…', group: 'Actions', keywords: ['n1'] })
    expect(byId(cmds, 'action:scale')).toBeUndefined()
    byId(cmds, 'action:drain')!.run()
    expect(workload).toHaveBeenCalledWith('drain')

    const ro = buildCommands({ ...c, readOnly: true })
    for (const id of ['action:cordon', 'action:uncordon', 'action:drain']) {
      expect(byId(ro, id)?.disabled).toBe('Cluster is read-only')
    }
  })
})

it('offers the Security Center views it is given', () => {
  const securityPosture = vi.fn()
  const securityVulnerabilities = vi.fn()
  const base = ctx()
  expect(byId(buildCommands(base), 'view:security-posture')).toBeUndefined()
  const cmds = buildCommands({ ...base, run: { ...base.run, securityPosture, securityVulnerabilities } })
  byId(cmds, 'view:security-posture')!.run()
  byId(cmds, 'view:security-vulnerabilities')!.run()
  expect(securityPosture).toHaveBeenCalled()
  expect(securityVulnerabilities).toHaveBeenCalled()
})
