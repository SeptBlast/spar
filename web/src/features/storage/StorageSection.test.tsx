import { render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { Polled } from '@/features/resources/usePolledCall'
import { SparError } from '@/transport/transport'
import type { StorageClassUsage, StorageSummary } from '@/transport/types'
import { StorageSection } from './StorageSection'
import { usedFraction, volumeLevel } from './volumeUsage'

const G = 2 ** 30

const cls = (over: Partial<StorageClassUsage>): StorageClassUsage => ({
  name: 'gp3',
  provisioner: 'ebs.csi.aws.com',
  claims: 0,
  bound: 0,
  pending: 0,
  lost: 0,
  requestedBytes: 0,
  capacityBytes: 0,
  usedBytes: 0,
  usedCapacityBytes: 0,
  usedClaims: 0,
  ...over,
})

const show = (data: StorageSummary | null, error: Polled<StorageSummary>['error'] = null) =>
  render(<StorageSection summary={{ data, error, busy: false, refresh: () => {} }} />)

const cells = (table: HTMLElement) =>
  within(table)
    .getAllByRole('row')
    .slice(1)
    .map((r) => within(r).getAllByRole('cell').map((c) => c.textContent))

describe('StorageSection', () => {
  it('groups classes by provider, the largest first, with claims, capacity, usage and pool', () => {
    show({
      classes: [
        cls({ name: '', provisioner: '(none)', claims: 1, pending: 1, requestedBytes: G }),
        cls({ name: 'gp2', claims: 1, lost: 1 }),
        cls({
          default: true,
          reclaimPolicy: 'Delete',
          allowExpansion: true,
          claims: 3,
          bound: 2,
          pending: 1,
          requestedBytes: 30 * G,
          capacityBytes: 20 * G,
          usedBytes: 9 * G,
          usedCapacityBytes: 10 * G,
          usedClaims: 1,
        }),
        cls({ name: 'lvm', provisioner: 'topolvm.io', poolReported: true, poolBytes: 100 * G }),
      ],
      volumes: {},
    })
    expect(screen.getAllByRole('region').map((r) => r.getAttribute('aria-label'))).toEqual([
      'Provider ebs.csi.aws.com',
      'Provider (none)',
      'Provider topolvm.io',
    ])
    const ebs = screen.getByRole('region', { name: 'Provider ebs.csi.aws.com' })
    expect(within(ebs).getByText('4 claims · 20Gi bound')).toBeInTheDocument()
    expect(cells(within(ebs).getByRole('table'))).toEqual([
      ['gp2', '1(1 lost)', '0', '0', '—', '—'],
      ['gp3defaultDelete · expandable', '3(1 pending)', '30Gi', '20Gi', '9Gi90%', '—'],
    ])
    // Against the reporting volume's size (9 of 10), not all bound capacity.
    const bar = within(ebs).getByRole('progressbar', { name: 'gp3 used' })
    expect(bar).toHaveAttribute('aria-valuenow', '90')
    expect(bar).toHaveAttribute('data-level', 'warn')
    expect(within(ebs).getByRole('progressbar', { name: 'ebs.csi.aws.com used' })).toBeInTheDocument()
    expect(screen.getByText('(no class)')).toBeInTheDocument()
    expect(within(screen.getByRole('region', { name: 'Provider topolvm.io' })).getByText('100Gi')).toBeInTheDocument()
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('never adds up pool capacity: classes can share one pool', () => {
    const pool = { poolReported: true, poolBytes: 100 * G }
    show({ classes: [cls({ name: 'xfs', ...pool }), cls({ name: 'ext4', ...pool })], volumes: {} })
    const region = screen.getByRole('region', { name: 'Provider ebs.csi.aws.com' })
    expect(within(region).getAllByText('100Gi')).toHaveLength(2)
    expect(region).not.toHaveTextContent('200Gi')
  })

  it('shows why usage is partial and what could not be read', () => {
    show({
      classes: [],
      volumes: {},
      usageError: 'Volume usage needs permission to get nodes/proxy',
      notices: ['No permission to list StorageClasses: providers are unknown'],
    })
    expect(screen.getAllByRole('status').map((s) => s.textContent)).toEqual([
      'No permission to list StorageClasses: providers are unknown',
      'Volume usage needs permission to get nodes/proxy. Used counts only what was reported.',
    ])
    expect(screen.getByText('No StorageClasses or claims in this cluster.')).toBeInTheDocument()
  })

  it('says it is loading, then why it could not', () => {
    const r = show(null)
    expect(screen.getByText('Loading storage…')).toBeInTheDocument()
    r.unmount()
    show(null, new SparError('forbidden', 'no access'))
    expect(screen.getByRole('status')).toHaveTextContent('Could not load storage: no access')
    expect(screen.queryByText('Loading storage…')).toBeNull()
  })

  it('is amber past 80% and red past 90%', () => {
    expect([0.8, 0.801, 0.9, 0.901].map(volumeLevel)).toEqual(['ok', 'warn', 'warn', 'high'])
    expect(usedFraction(undefined)).toBe(-1)
    expect(usedFraction({ usedBytes: 1, capacityBytes: 0 })).toBe(-1)
  })
})
