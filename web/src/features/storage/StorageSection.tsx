import { Database } from 'lucide-react'
import { UsageBar } from '@/features/details/ResourcesCard'
import type { Polled } from '@/features/resources/usePolledCall'
import { formatBytes } from '@/lib/quantity'
import { cn } from '@/lib/utils'
import type { StorageClassUsage, StorageSummary } from '@/transport/types'

const frac = (a: number, b: number) => (b > 0 ? a / b : 0)

interface Group {
  provisioner: string
  classes: StorageClassUsage[]
  claims: number
  capacity: number
  used: number
  usedClaims: number
  pool: number
  poolReported: boolean
}

function groups(classes: StorageClassUsage[]): Group[] {
  const by = new Map<string, Group>()
  for (const c of classes) {
    let g = by.get(c.provisioner)
    if (!g) {
      g = { provisioner: c.provisioner, classes: [], claims: 0, capacity: 0, used: 0, usedClaims: 0, pool: 0, poolReported: false }
      by.set(c.provisioner, g)
    }
    g.classes.push(c)
    g.claims += c.claims
    g.capacity += c.capacityBytes
    g.used += c.usedBytes
    g.usedClaims += c.usedClaims
    g.pool += c.poolBytes ?? 0
    g.poolReported ||= !!c.poolReported
  }
  // Busiest provisioners first; ones with no claims (unused classes) last.
  return [...by.values()].sort((a, b) => b.capacity - a.capacity || a.provisioner.localeCompare(b.provisioner))
}

/**
 * StorageSection shows a cluster's storage per volume provider
 * (provisioner) and StorageClass: claims by phase, requested and bound
 * capacity, live usage of mounted claims (kubelet stats) and the free pool
 * capacity a CSI driver publishes. Usage needs nodes/proxy; without it the
 * allocated numbers still show with a notice.
 */
export function StorageSection({ summary }: { summary: Polled<StorageSummary> }) {
  const data = summary.data
  if (!data) {
    return summary.error ? (
      <p role="alert" className="text-xs text-status-error">
        Could not load storage: {summary.error.message}
      </p>
    ) : (
      <p className="text-xs text-muted-foreground">Loading storage…</p>
    )
  }
  const gs = groups(data.classes ?? [])
  return (
    <div className="grid gap-3">
      {data.usageError && (
        <p data-testid="storage-usage-notice" className="text-xs text-status-warn">
          {data.usageError}. Allocated numbers are complete; Used shows only what was reported.
        </p>
      )}
      {gs.length === 0 && <p className="text-xs text-muted-foreground">No StorageClasses or claims in this cluster.</p>}
      {gs.map((g) => (
        <section key={g.provisioner} aria-label={`Provider ${g.provisioner}`} className="grid gap-2 rounded-md border p-3 text-xs">
          <header className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <span className="flex items-center gap-1.5 font-semibold">
              <Database aria-hidden className="size-3.5 text-muted-foreground" />
              <span className="font-mono">{g.provisioner}</span>
            </span>
            <span className="text-muted-foreground">
              {g.claims} {g.claims === 1 ? 'claim' : 'claims'} · {formatBytes(g.capacity)} allocated
            </span>
            {g.usedClaims > 0 && (
              <span className="flex items-center gap-1.5" title={`${g.usedClaims} mounted claims reported usage`}>
                <span className="text-muted-foreground">Used {formatBytes(g.used)}</span>
                <UsageBar fraction={frac(g.used, g.capacity)} label={g.provisioner} what="used" />
              </span>
            )}
            <span className="ml-auto text-muted-foreground" title="Free capacity published by the CSI driver (CSIStorageCapacity)">
              Pool free: {g.poolReported ? formatBytes(g.pool) : 'not reported'}
            </span>
          </header>
          <table className="w-full text-left">
            <thead className="text-muted-foreground">
              <tr>
                <th className="py-1 pr-3 font-medium">StorageClass</th>
                <th className="py-1 pr-3 text-right font-medium">Claims</th>
                <th className="py-1 pr-3 text-right font-medium">Requested</th>
                <th className="py-1 pr-3 text-right font-medium">Allocated</th>
                <th className="py-1 pr-3 font-medium">Used</th>
                <th className="py-1 pr-3 text-right font-medium">Pool free</th>
              </tr>
            </thead>
            <tbody>
              {g.classes.map((c) => (
                <tr key={c.name} className="border-t">
                  <td className="py-1 pr-3">
                    <span className="font-mono">{c.name || '(no class)'}</span>
                    {c.default && <span className="ml-1.5 rounded bg-accent px-1 text-[10px]">default</span>}
                    <span className="ml-1.5 text-muted-foreground">
                      {[c.reclaimPolicy, c.allowExpansion && 'expandable'].filter(Boolean).join(' · ')}
                    </span>
                  </td>
                  <td className="py-1 pr-3 text-right tabular-nums" title={`${c.bound} bound, ${c.pending} pending, ${c.lost} lost`}>
                    {c.claims}
                    {c.pending > 0 && <span className="ml-1 text-status-warn">({c.pending} pending)</span>}
                    {c.lost > 0 && <span className="ml-1 text-status-error">({c.lost} lost)</span>}
                  </td>
                  <td className="py-1 pr-3 text-right tabular-nums">{formatBytes(c.requestedBytes)}</td>
                  <td className="py-1 pr-3 text-right tabular-nums">{formatBytes(c.capacityBytes)}</td>
                  <td className="py-1 pr-3">
                    {c.usedClaims > 0 ? (
                      <span className="flex items-center gap-1.5" title={`${c.usedClaims} of ${c.bound} bound claims mounted and reporting`}>
                        <span className="w-14 text-right tabular-nums">{formatBytes(c.usedBytes)}</span>
                        <UsageBar fraction={frac(c.usedBytes, c.capacityBytes)} label={c.name} what="used" />
                      </span>
                    ) : (
                      <span className="text-muted-foreground">—</span>
                    )}
                  </td>
                  <td className={cn('py-1 pr-3 text-right tabular-nums', !c.poolReported && 'text-muted-foreground')}>
                    {c.poolReported ? formatBytes(c.poolBytes ?? 0) : '—'}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </section>
      ))}
    </div>
  )
}
