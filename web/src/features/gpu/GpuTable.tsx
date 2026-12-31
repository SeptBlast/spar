import { formatValue } from '@/features/metrics/series'
import { formatBytes } from '@/lib/quantity'
import { cn } from '@/lib/utils'
import type { GPUStat } from '@/transport/types'

const MIB = 2 ** 20
const COLUMNS = ['GPU', 'Model', 'Util', 'Framebuffer', 'Temp', 'Power', 'Last XID', 'XIDs 24h', 'Pod']

const value = (unit: string, v: number | null) => (v == null ? '—' : formatValue(unit, v))

/** Used of used plus free. */
function framebuffer({ fbUsedMiB: used, fbFreeMiB: free }: GPUStat): string {
  if (used == null) return '—'
  const text = formatBytes(used * MIB)
  return free == null ? text : `${text} / ${formatBytes((used + free) * MIB)}`
}

/** GpuTable is a row per GPU, or MIG instance; one with a XID error is red. */
export function GpuTable({ gpus }: { gpus: GPUStat[] }) {
  return (
    <div className="overflow-x-auto">
      <table className="w-full whitespace-nowrap tabular-nums">
        <thead>
          <tr className="text-left text-muted-foreground">
            {COLUMNS.map((c) => (
              <th key={c} className="pr-3 font-medium">
                {c}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {gpus.map((g) => (
            <tr
              key={`${g.uuid}/${g.index}/${g.instance ?? ''}/${g.namespace ?? ''}/${g.pod ?? ''}`}
              className={cn(g.lastXid ? 'text-status-error' : undefined)}
            >
              <td className="pr-3">{g.instance ? `${g.index}/${g.instance}` : g.index}</td>
              <td className="pr-3">{g.model}</td>
              <td className="pr-3">{value('percent', g.util)}</td>
              <td className="pr-3">{framebuffer(g)}</td>
              <td className="pr-3">{value('celsius', g.tempC)}</td>
              <td className="pr-3">{value('watts', g.powerW)}</td>
              <td className="pr-3">{g.lastXid ?? '—'}</td>
              <td className="pr-3">{g.xids24h ?? '—'}</td>
              <td>{g.pod ? `${g.namespace}/${g.pod}` : '—'}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
