import { describe, expect, it } from 'vitest'
import type { Row } from '@/transport/types'
import { groupApplications, rollUp, type Workload } from './applications'

const DEPLOY = { group: 'apps', version: 'v1', resource: 'deployments' }

function wl(name: string, labels: Record<string, string>, opts: { ns?: string; status?: string } = {}): Workload {
  const namespace = opts.ns ?? 'default'
  const row: Row = {
    key: `c1/${namespace}/${name}`,
    uid: name,
    cluster: 'c1',
    namespace,
    name,
    resourceVersion: '1',
    cells: [],
    status: opts.status ?? 'ok',
    createdAt: '2026-10-20T00:00:00Z',
    labels,
  }
  return { gvr: DEPLOY, kind: 'Deployment', row }
}

describe('applications model', () => {
  it('rolls pending up as warn', () => {
    expect(rollUp(['ok', 'pending'])).toBe('warn')
    expect(rollUp(['pending', 'error'])).toBe('error')
    expect(rollUp(['ok'])).toBe('ok')
  })

  it('keeps a workload labelled app=Other apart from the unlabelled bucket', () => {
    const groups = groupApplications([wl('a', { app: 'Other' }), wl('b', {})])
    expect(groups).toHaveLength(2)
    const labelled = groups.find((g) => !g.unlabelled)!
    const fallback = groups.find((g) => g.unlabelled)!
    expect(labelled.name).toBe('Other')
    expect(labelled.workloads.map((w) => w.row.name)).toEqual(['a'])
    expect(fallback.workloads.map((w) => w.row.name)).toEqual(['b'])
    expect(groups.at(-1)).toBe(fallback)
    expect(labelled.key).not.toBe(fallback.key)
  })

  it('splits same-named applications across namespaces and names the namespace', () => {
    const groups = groupApplications([
      wl('api', { app: 'shop' }, { ns: 'team-a' }),
      wl('api', { app: 'shop' }, { ns: 'team-b' }),
      wl('web', { app: 'shop' }, { ns: 'team-a' }),
      wl('solo', { app: 'blog' }, { ns: 'team-a' }),
    ])
    expect(groups.map((g) => [g.name, g.namespace ?? null, g.workloads.length])).toEqual([
      ['blog', null, 1],
      ['shop', 'team-a', 2],
      ['shop', 'team-b', 1],
    ])
    expect(new Set(groups.map((g) => g.key)).size).toBe(3)
  })

  it('orders with the shared collator: numeric and case-insensitive', () => {
    const groups = groupApplications([
      wl('x1', { app: 'app10' }),
      wl('x2', { app: 'Beta' }),
      wl('x3', { app: 'app2' }),
      wl('x4', { app: 'alpha' }),
    ])
    expect(groups.map((g) => g.name)).toEqual(['alpha', 'app2', 'app10', 'Beta'])
  })

  it('reuses unchanged groups from the previous result (stable identities)', () => {
    const a = wl('a', { app: 'one' })
    const b = wl('b', { app: 'two' })
    const first = groupApplications([a, b])
    const b2 = wl('b', { app: 'two' }, { status: 'error' })
    // Fresh Workload wrappers around the same rows still count as unchanged.
    const second = groupApplications([{ ...a }, b2], first)
    expect(second[0]).toBe(first[0])
    expect(second[1]).not.toBe(first[1])
    expect(second[1].health).toBe('error')
  })
})
