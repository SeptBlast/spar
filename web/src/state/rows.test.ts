import { describe, expect, it } from 'vitest'
import { acceptsEvent, bufferEvent } from '@/features/resources/useSubscription'
import type { ColumnHeader, Row, SparEvent } from '@/transport/types'
import { AGE_COLUMN, applyEvent, EMPTY_ROWS, sortKeys, type RowState } from './rows'

const cols: ColumnHeader[] = [
  { name: 'Name', type: 'string' },
  { name: 'Namespace', type: 'string' },
  { name: 'Restarts', type: 'integer' },
  { name: 'GPUs', type: 'string' },
  { name: 'Last Schedule', type: 'date' },
]

function row(name: string, over: Partial<Row> = {}, cells: string[] = ['0', '', '']): Row {
  return {
    key: `c1/${name}`,
    uid: name,
    cluster: 'c1',
    namespace: 'default',
    name,
    resourceVersion: '1',
    cells,
    status: 'ok',
    createdAt: '2026-10-20T00:00:00Z',
    labels: {},
    ...over,
  }
}

function snap(rows: Row[], subId = 'sub-1'): SparEvent {
  return { type: 'snapshot', subId, columns: cols, rows }
}

describe('applyEvent', () => {
  it('snapshot then delta (add, update, remove) yields sorted order and byKey', () => {
    let s: RowState = applyEvent(EMPTY_ROWS, snap([row('charlie'), row('alpha')]))
    expect(s.columns).toEqual(cols)
    expect(s.order).toEqual(['c1/alpha', 'c1/charlie'])

    s = applyEvent(s, {
      type: 'delta',
      subId: 'sub-1',
      added: [row('bravo')],
      updated: [row('charlie', { status: 'error', resourceVersion: '2' })],
      removed: ['c1/alpha'],
    })
    expect(s.order).toEqual(['c1/bravo', 'c1/charlie'])
    expect([...s.byKey.keys()].sort()).toEqual(['c1/bravo', 'c1/charlie'])
    expect(s.byKey.get('c1/charlie')?.status).toBe('error')
    expect(s.byKey.get('c1/charlie')?.resourceVersion).toBe('2')
    expect(s.byKey.has('c1/alpha')).toBe(false)
  })

  it('is pure: the previous state is not mutated', () => {
    const a = applyEvent(EMPTY_ROWS, snap([row('alpha')]))
    const b = applyEvent(a, { type: 'delta', subId: 'sub-1', added: [row('bravo')], removed: ['c1/alpha'] })
    expect(a.order).toEqual(['c1/alpha'])
    expect(a.byKey.has('c1/alpha')).toBe(true)
    expect(a.byKey.has('c1/bravo')).toBe(false)
    expect(b.order).toEqual(['c1/bravo'])
  })

  it('an update for an unknown key is an upsert', () => {
    const s = applyEvent(applyEvent(EMPTY_ROWS, snap([])), {
      type: 'delta',
      subId: 'sub-1',
      updated: [row('zulu')],
    })
    expect(s.order).toEqual(['c1/zulu'])
  })

  it('resync replaces the state', () => {
    const s = applyEvent(applyEvent(EMPTY_ROWS, snap([row('alpha'), row('bravo')])), {
      type: 'resync',
      subId: 'sub-1',
      columns: [{ name: 'Name', type: 'string' }],
      rows: [row('xray')],
    })
    expect(s.columns).toEqual([{ name: 'Name', type: 'string' }])
    expect(s.order).toEqual(['c1/xray'])
    expect(s.byKey.size).toBe(1)
  })

  it('treats missing columns and rows in snapshot/resync as empty', () => {
    const s = applyEvent(applyEvent(EMPTY_ROWS, snap([row('alpha')])), { type: 'resync', subId: 'sub-1' })
    expect(s.columns).toEqual([])
    expect(s.order).toEqual([])
    expect(s.byKey.size).toBe(0)
    const t = applyEvent(EMPTY_ROWS, { type: 'snapshot', subId: 'sub-1' })
    expect(t.columns).toEqual([])
    expect(t.order).toEqual([])
  })

  it('ignores events that carry no rows', () => {
    const s = applyEvent(EMPTY_ROWS, snap([row('alpha')]))
    expect(applyEvent(s, { type: 'object-deleted', subId: 'sub-1' })).toBe(s)
  })

  it('keeps order sorted by the given sort key across deltas', () => {
    const sort = { column: 'Restarts', desc: false }
    let s = applyEvent(EMPTY_ROWS, snap([row('a', {}, ['10', '', '']), row('b', {}, ['9', '', ''])]), sort)
    expect(s.order).toEqual(['c1/b', 'c1/a'])
    s = applyEvent(s, { type: 'delta', subId: 'sub-1', added: [row('c', {}, ['100', '', ''])] }, sort)
    expect(s.order).toEqual(['c1/b', 'c1/a', 'c1/c'])
  })
})

describe('sortKeys', () => {
  const base = applyEvent(
    EMPTY_ROWS,
    snap([
      row('n1', { createdAt: '2026-10-19T00:00:00Z' }, ['10', '8/8', '2026-10-01T00:00:00Z']),
      row('n2', { createdAt: '2026-10-20T00:00:00Z' }, ['9', '16/16 MIG', '']),
      row('n3', { createdAt: '2026-10-18T00:00:00Z' }, ['100', '2/8', '2026-09-01T00:00:00Z']),
      row('n4', { createdAt: '2026-10-17T00:00:00Z' }, ['0', '', '2026-10-10T00:00:00Z']),
    ]),
  )
  const names = (keys: string[]) => keys.map((k) => k.slice(3))

  it('sorts integer columns numerically', () => {
    expect(names(sortKeys(base, { column: 'Restarts', desc: false }))).toEqual(['n4', 'n2', 'n1', 'n3'])
    expect(names(sortKeys(base, { column: 'Restarts', desc: true }))).toEqual(['n3', 'n1', 'n2', 'n4'])
  })

  it('sorts the GPUs column numerically by allocatable', () => {
    expect(names(sortKeys(base, { column: 'GPUs', desc: false }))).toEqual(['n4', 'n3', 'n1', 'n2'])
  })

  it('sorts the Accelerator column by family, then product', () => {
    const accel = (family: string) => ({ vendor: 'nvidia', family, product: '', memoryMiB: 0, mig: false, resource: 'nvidia.com/gpu', count: 1, allocatable: 1 })
    const cols = [
      { name: 'Name', type: 'string' },
      { name: 'Accelerator', type: 'string' },
    ]
    const s = applyEvent(EMPTY_ROWS, {
      type: 'snapshot',
      subId: 's',
      columns: cols,
      rows: [
        { ...row('a', {}, ['A100 · Ampere']), accelerator: accel('Ampere') },
        { ...row('b', {}, ['L40S · Ada Lovelace']), accelerator: accel('Ada Lovelace') },
        { ...row('c', {}, ['']) },
        { ...row('d', {}, ['H100 · Hopper']), accelerator: accel('Hopper') },
        { ...row('e', {}, ['L4 · Ada Lovelace']), accelerator: accel('Ada Lovelace') },
      ],
    })
    expect(names(sortKeys(s, { column: 'Accelerator', desc: false }))).toEqual(['c', 'e', 'b', 'a', 'd'])
  })

  it('sorts date columns by time', () => {
    expect(names(sortKeys(base, { column: 'Last Schedule', desc: false }))).toEqual(['n2', 'n3', 'n1', 'n4'])
  })

  it('sorts the client Age column youngest first', () => {
    expect(names(sortKeys(base, { column: AGE_COLUMN, desc: false }))).toEqual(['n2', 'n1', 'n3', 'n4'])
  })

  it('sorts strings with a locale compare', () => {
    const s = applyEvent(EMPTY_ROWS, snap([row('beta'), row('Alpha'), row('gamma')]))
    expect(names(sortKeys(s, { column: 'Name', desc: false }))).toEqual(['Alpha', 'beta', 'gamma'])
  })
})

describe('acceptsEvent (useSubscription filter)', () => {
  it('accepts row events for its own subId only', () => {
    expect(acceptsEvent('sub-1', snap([], 'sub-1'))).toBe(true)
    expect(acceptsEvent('sub-1', snap([], 'sub-2'))).toBe(false)
    expect(acceptsEvent('sub-1', { type: 'delta', subId: 'sub-2', added: [row('x')] })).toBe(false)
    expect(acceptsEvent('sub-1', { type: 'resync', subId: 'sub-1' })).toBe(true)
  })

  it('ignores non-row events even with a matching subId', () => {
    expect(acceptsEvent('sub-1', { type: 'object-deleted', subId: 'sub-1' })).toBe(false)
    expect(
      acceptsEvent('sub-1', {
        type: 'cluster-state',
        cluster: {
          id: 'c1',
          name: 'c1',
          server: '',
          defaultNamespace: 'default',
          file: '',
          source: '',
          provider: 'generic',
          state: 'ready',
          tags: { production: false, readOnly: false },
        },
      }),
    ).toBe(false)
  })
})

describe('bufferEvent (useSubscription pre-resolve buffer)', () => {
  const d = (subId: string, n: string): SparEvent => ({ type: 'delta', subId, added: [row(n)] })

  it('a snapshot drops earlier buffered events of the same subscription', () => {
    let b: SparEvent[] = []
    b = bufferEvent(b, d('sub-1', 'a'), 10)
    b = bufferEvent(b, d('sub-2', 'x'), 10)
    b = bufferEvent(b, snap([row('s')], 'sub-1'), 10)
    expect(b.map((e) => `${e.type}:${'subId' in e ? e.subId : ''}`)).toEqual(['delta:sub-2', 'snapshot:sub-1'])
  })

  it('evicts the oldest event, not the newest, when full', () => {
    let b: SparEvent[] = []
    for (const n of ['a', 'b', 'c', 'd']) b = bufferEvent(b, d('sub-2', n), 3)
    expect(b).toHaveLength(3)
    expect(b.map((e) => (e.type === 'delta' ? e.added?.[0].name : ''))).toEqual(['b', 'c', 'd'])
  })

  it('never evicts a snapshot, however many deltas follow', () => {
    let b: SparEvent[] = []
    b = bufferEvent(b, snap([row('mine')], 'sub-1'), 5)
    for (let i = 0; i < 50; i++) b = bufferEvent(b, d('sub-other', `n${i}`), 5)
    expect(b).toHaveLength(5)
    expect(b.filter((e) => e.type === 'snapshot' && e.subId === 'sub-1')).toHaveLength(1)
  })
})
