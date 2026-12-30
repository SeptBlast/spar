import { useTransport } from '@/app/spar'
import { useHelmCall } from '@/features/helm/useHelmCall'
import { cn } from '@/lib/utils'
import type { TrivyReport } from '@/transport/types'
import { SEVERITY_CLASS } from './severity'

/** The findings of one Trivy Operator report. */
export function ReportItems({ report }: { report: TrivyReport }) {
  const transport = useTransport()
  const detail = useHelmCall(() => transport.call('SecurityReport', report.ref), [report.ref])
  const items = detail.data?.items ?? []
  return (
    <section aria-label={`Report ${report.ref.name}`} className="max-h-[55%] shrink-0 overflow-auto border-t text-xs">
      {detail.loading && <p className="p-3 text-muted-foreground">Loading report…</p>}
      {detail.error && (
        <p role="alert" className="p-3 text-status-error">
          {detail.error}
        </p>
      )}
      {items.length > 0 && (
        <table className="w-full">
          <thead className="sticky top-0 bg-background text-left text-muted-foreground">
            <tr>
              {['Severity', 'ID', 'Package or target', 'Installed', 'Fixed in', 'Description'].map((h) => (
                <th key={h} className="px-3 py-1 font-medium">
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {items.map((i, n) => (
              <tr key={n} className="border-t align-top">
                <td className="px-3 py-1">
                  <span className={cn('rounded px-1.5', SEVERITY_CLASS[i.severity])}>{i.severity}</span>
                </td>
                <td className="px-3 py-1 font-mono">
                  {/* Only web links are opened. */}
                  {i.link.startsWith('https://') ? (
                    <button type="button" className="underline underline-offset-2" onClick={() => transport.openURL(i.link)}>
                      {i.id}
                    </button>
                  ) : (
                    i.id
                  )}
                </td>
                <td className="px-3 py-1">{i.package || i.target}</td>
                <td className="px-3 py-1">{i.installed}</td>
                <td className="px-3 py-1">{i.fixed}</td>
                <td className="px-3 py-1">{[i.title, i.detail].filter(Boolean).join(': ')}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {!!detail.data?.truncated && <p className="p-3 text-muted-foreground">{detail.data.truncated} more not shown.</p>}
      {detail.data && items.length === 0 && <p className="p-3 text-muted-foreground">Nothing found.</p>}
    </section>
  )
}
