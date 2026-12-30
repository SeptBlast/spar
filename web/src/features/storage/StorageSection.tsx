import { Database } from 'lucide-react'
import { UsageBar } from '@/features/details/ResourcesCard'
import type { Polled } from '@/features/resources/usePolledCall'
import { formatBytes } from '@/lib/quantity'
import type { StorageClassUsage, StorageSummary } from '@/transport/types'
import { usedFraction, volumeLevel } from './volumeUsage'

interface Provider {
  provisioner: string
  classes: StorageClassUsage[]
  claims: number
  capacityBytes: number
  usedBytes: number
  usedCapacityBytes: number
  usedClaims: number
}

/** Classes by provisioner, the largest bound capacity first. */
function providers(classes: StorageClassUsage[]): Provider[] {
  const by = new Map<string, Provider>()
  for (const c of classes) {
    let p = by.get(c.provisioner)
    if (!p) {
      p = {
        provisioner: c.provisioner,
        classes: [],
        claims: 0,
        capacityBytes: 0,
        usedBytes: 0,
        usedCapacityBytes: 0,
        usedClaims: 0,
      }
      by.set(c.provisioner, p)
    }
    p.classes.push(c)
    p.claims += c.claims
    p.capacityBytes += c.capacityBytes
    p.usedBytes += c.usedBytes
    p.usedCapacityBytes += c.usedCapacityBytes
    p.usedClaims += c.usedClaims
  }
  return [...by.values()].sort((a, b) => b.capacityBytes - a.capacityBytes || a.provisioner.localeCompare(b.provisioner))
}

/** Used bytes and the share of the reporting volumes' size. */
function Used({ usage, label, reporting }: { usage: StorageClassUsage | Provider; label: string; reporting: string }) {
  return (
    <span className="flex items-center gap-1.5" title={reporting}>
      <span className="tabular-nums">{formatBytes(usage.usedBytes)}</span>
      <UsageBar
        fraction={usedFraction({ usedBytes: usage.usedBytes, capacityBytes: usage.usedCapacityBytes })}
        label={label}
        what="used"
        levelOf={volumeLevel}
      />
    </span>
  )
}

const claimCount = (n: number) => `${n} ${n === 1 ? 'claim' : 'claims'}`

const HEADERS = ['StorageClass', 'Claims', 'Requested', 'Bound', 'Used', 'Pool free']

/**
 * StorageSection is the Overview's storage per volume provider (provisioner)
 * and StorageClass: claims by phase, requested and bound capacity, live usage
 * of mounted claims and the free pool capacity a CSI driver publishes. Pool
 * capacity is per class only: classes can share a pool, so it is never summed.
 */
export function StorageSection({ summary }: { summary: Polled<StorageSummary> }) {
  const { data, error } = summary
  return (
    <div className="grid gap-3 text-xs">
      {error && (
        <p role="status" className="text-status-error">
          Could not load storage: {error.message}
        </p>
      )}
      {!data && !error && <p className="text-muted-foreground">Loading storage…</p>}
      {data?.notices?.map((n) => (
        <p key={n} role="status" className="text-status-warn">
          {n}
        </p>
      ))}
      {data?.usageError && (
        <p role="status" className="text-status-warn">
          {data.usageError}. Used counts only what was reported.
        </p>
      )}
      {data && data.classes.length === 0 && <p className="text-muted-foreground">No StorageClasses or claims in this cluster.</p>}
      {providers(data?.classes ?? []).map((p) => (
        <section key={p.provisioner} aria-label={`Provider ${p.provisioner}`} className="grid gap-2 rounded-md border bg-card p-3">
          <header className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <span className="flex items-center gap-1.5 font-semibold">
              <Database aria-hidden className="size-3.5 text-muted-foreground" />
              <span className="font-mono">{p.provisioner}</span>
            </span>
            <span className="text-muted-foreground">
              {claimCount(p.claims)} · {formatBytes(p.capacityBytes)} bound
            </span>
            {p.usedClaims > 0 && (
              <Used usage={p} label={p.provisioner} reporting={`${claimCount(p.usedClaims)} reported usage`} />
            )}
          </header>
          <table aria-label={`${p.provisioner} classes`} className="w-full">
            <thead>
              <tr className="border-b text-left text-muted-foreground">
                {HEADERS.map((h) => (
                  <th
                    key={h}
                    className="py-1 pr-3 font-medium"
                    title={h === 'Pool free' ? 'Free capacity published by the CSI driver; classes may share one pool' : undefined}
                  >
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {p.classes.map((c) => {
                const name = c.name || '(no class)'
                return (
                  <tr key={c.name} className="border-b border-border/50">
                    <td className="py-1 pr-3">
                      <span className="font-mono">{name}</span>
                      {c.default && <span className="ml-1.5 rounded bg-accent px-1">default</span>}
                      <span className="ml-1.5 text-muted-foreground">
                        {[c.reclaimPolicy, c.allowExpansion && 'expandable'].filter(Boolean).join(' · ')}
                      </span>
                    </td>
                    <td className="py-1 pr-3 tabular-nums" title={`${c.bound} bound, ${c.pending} pending, ${c.lost} lost`}>
                      {c.claims}
                      {c.pending > 0 && <span className="ml-1 text-status-warn">({c.pending} pending)</span>}
                      {c.lost > 0 && <span className="ml-1 text-status-error">({c.lost} lost)</span>}
                    </td>
                    <td className="py-1 pr-3 tabular-nums">{formatBytes(c.requestedBytes)}</td>
                    <td className="py-1 pr-3 tabular-nums">{formatBytes(c.capacityBytes)}</td>
                    <td className="py-1 pr-3">
                      {c.usedClaims > 0 ? (
                        <Used usage={c} label={name} reporting={`${c.usedClaims} of ${c.bound} bound claims reported usage`} />
                      ) : (
                        <span className="text-muted-foreground">—</span>
                      )}
                    </td>
                    <td className="py-1 pr-3 tabular-nums">{c.poolReported ? formatBytes(c.poolBytes ?? 0) : '—'}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </section>
      ))}
    </div>
  )
}
