import { useState, type FormEvent } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useHelmCall } from '@/features/helm/useHelmCall'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { useAppSettings } from '@/features/settings/appSettings'
import { useSettingsDialog } from '@/features/settings/settingsDialogStore'
import { usePane } from '@/state/panes'
import type { CostLine } from '@/transport/types'

/** Formats an amount to at most `digits` decimals; a smaller cost is not shown as nothing. */
function money(digits: number) {
  const format = new Intl.NumberFormat('en-US', { minimumFractionDigits: 2, maximumFractionDigits: digits })
  const least = 10 ** -digits
  return (v: number) => (v > 0 && v < least ? `<${format.format(least)}` : format.format(v))
}
/** Small requests cost fractions of a cent an hour. */
const hourly = money(4)
const monthly = money(2)

const editPrices = (cluster: string | null | undefined) =>
  useSettingsDialog.getState().show({ tab: 'prices', cluster: cluster ?? undefined })

/**
 * The Cost view (spec §6.4): what the pods of the pane's cluster request,
 * priced per namespace and per top-level workload. It reads when opened, on
 * Refresh and after the settings are saved.
 */
export function CostView({ paneId }: { paneId: string }) {
  const cluster = usePaneCluster(paneId)
  const namespaces = usePane(paneId)?.namespaces.join(', ') ?? ''
  return <Costs key={`${cluster}|${namespaces}`} cluster={cluster} initial={namespaces} />
}

function Costs({ cluster, initial }: { cluster: string | null | undefined; initial: string }) {
  const transport = useTransport()
  const revision = useAppSettings((s) => s.revision)
  const [typed, setTyped] = useState(initial)
  const [asked, setAsked] = useState({ namespaces: initial, round: 0 })
  const cost = useHelmCall(
    cluster
      ? () => transport.call('CostSummary', cluster, asked.namespaces.split(/[\s,]+/).filter(Boolean))
      : null,
    [cluster, asked, revision],
  )
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setAsked((a) => ({ namespaces: typed.trim(), round: a.round + 1 }))
  }
  const data = cost.data

  return (
    <div className="flex min-h-0 flex-1 flex-col text-xs">
      <form onSubmit={submit} className="flex h-9 shrink-0 items-center gap-2 border-b px-3">
        <span className="font-semibold">Cost</span>
        <Input
          aria-label="Namespaces"
          placeholder="All namespaces"
          className="h-6 w-56 text-xs"
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
        <Button type="submit" variant="outline" size="xs">
          Refresh
        </Button>
        {cost.loading && <span className="text-muted-foreground">Reading…</span>}
      </form>
      {cost.error && (
        <p role="alert" className="border-b px-3 py-1.5 text-status-error">
          {cost.error}
        </p>
      )}
      {data && (
        <p className="flex items-center gap-2 px-3 pt-1.5">
          <span>{data.source === 'cluster' ? 'Prices for this cluster' : 'Default prices'}</span>
          <Button variant="link" size="xs" className="h-auto p-0" onClick={() => editPrices(cluster)}>
            Edit prices
          </Button>
        </p>
      )}
      {data && !data.priced && (
        <div className="grid justify-items-center gap-2 p-6 text-center text-sm text-muted-foreground">
          <p>No prices are set, so there is nothing to cost.</p>
          <Button variant="outline" size="sm" onClick={() => editPrices(data.source === 'cluster' ? cluster : undefined)}>
            Set prices in Settings
          </Button>
        </div>
      )}
      {data?.priced && (
        <div className="min-h-0 flex-1 overflow-auto">
          <p className="px-3 py-1.5 text-muted-foreground">
            Cost of what running and pending pods request, not of what they use. A month is 730 hours.
          </p>
          {!!data.notices?.length && (
            <ul role="note" className="bg-status-warn/10 px-3 py-1.5 text-status-warn">
              {data.notices.map((n) => (
                <li key={n}>{n}</li>
              ))}
            </ul>
          )}
          {data.unpriced.length > 0 && (
            <p role="status" className="bg-status-warn/10 px-3 py-1.5 text-status-warn">
              No price for these GPUs, so they cost nothing here: {data.unpriced.join(', ')}
            </p>
          )}
          <CostTable name="Cost by namespace" currency={data.currency} lines={data.namespaces} />
          <CostTable name="Cost by workload" currency={data.currency} lines={data.workloads} workloads />
        </div>
      )}
    </div>
  )
}

function CostTable({
  name,
  currency,
  lines,
  workloads = false,
}: {
  name: string
  currency: string
  lines: CostLine[]
  workloads?: boolean
}) {
  const sorted = [...lines].sort((a, b) => b.total - a.total)
  return (
    <section className="pb-3">
      <h2 className="px-3 pt-2 pb-1 font-semibold">{name}</h2>
      {sorted.length === 0 ? (
        <p className="px-3 text-muted-foreground">No pods.</p>
      ) : (
        <table aria-label={name} className="w-full tabular-nums">
          <thead className="text-left text-muted-foreground">
            <tr>
              {[
                'Namespace',
                ...(workloads ? ['Workload'] : []),
                'Pods',
                'CPU per hour',
                'Memory per hour',
                'GPU per hour',
                `Per hour (${currency})`,
                `Per month (${currency})`,
              ].map((h) => (
                <th key={h} className="px-3 py-1 font-medium">
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {sorted.map((l) => (
              <tr key={`${l.namespace}/${l.owner ?? ''}`} className="border-t">
                <td className="px-3 py-1">{l.namespace}</td>
                {workloads && <td className="px-3 py-1 font-mono">{l.owner}</td>}
                <td className="px-3 py-1">{l.pods}</td>
                <td className="px-3 py-1">{hourly(l.cpuHour)}</td>
                <td className="px-3 py-1">{hourly(l.memoryHour)}</td>
                <td className="px-3 py-1">
                  {hourly(l.gpuHour)}
                  {l.defaultGpu && <span className="ml-1.5 text-muted-foreground">default GPU price</span>}
                  {l.mig && <span className="ml-1.5 text-muted-foreground">MIG slices priced as whole GPUs</span>}
                </td>
                <td className="px-3 py-1">{hourly(l.total)}</td>
                <td className="px-3 py-1 font-medium">{monthly(l.month)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  )
}
