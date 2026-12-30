import { useState, type FormEvent } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useHelmCall } from '@/features/helm/useHelmCall'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { cn } from '@/lib/utils'
import { usePane } from '@/state/panes'
import { FindingDetail } from './FindingDetail'
import { openObject } from './openObject'
import { SEVERITIES, SEVERITY_CLASS } from './severity'

/** The most findings drawn at once; filters reach the rest. */
export const MAX_FINDINGS = 500

/**
 * Security ▸ Posture (spec §6.9): the built-in checks of the pane's cluster,
 * run when the view opens and on Refresh. The namespace is asked of the
 * backend; severity and check filter what it returned.
 */
export default function PostureView({ paneId }: { paneId: string }) {
  const transport = useTransport()
  const cluster = usePaneCluster(paneId)
  const namespaces = usePane(paneId)?.namespaces
  const [namespace, setNamespace] = useState(namespaces?.length === 1 ? namespaces[0] : '')
  const [typed, setTyped] = useState(namespace)
  const [refresh, setRefresh] = useState(0)
  const [severity, setSeverity] = useState('')
  const [check, setCheck] = useState('')
  const [picked, setPicked] = useState<string | null>(null)
  const scan = useHelmCall(
    cluster ? () => transport.call('SecurityPosture', cluster, { namespace, severity: '', check: '' }) : null,
    [cluster, namespace, refresh],
  )
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setNamespace(typed.trim())
    setRefresh((n) => n + 1)
  }
  const data = scan.data
  const shown = (data?.findings ?? []).filter(
    (f) => (!severity || f.severity === severity) && (!check || f.check === check),
  )
  const selected = shown.find((f) => f.id === picked)

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <form onSubmit={submit} className="flex h-9 shrink-0 items-center gap-2 border-b px-3 text-xs">
        <span className="font-semibold">Security posture</span>
        <Input
          aria-label="Namespace to check"
          placeholder="All namespaces"
          className="h-6 w-40 text-xs"
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
        <select
          aria-label="Severity"
          className="rounded border bg-background px-1 py-0.5"
          value={severity}
          onChange={(e) => setSeverity(e.target.value)}
        >
          <option value="">All severities</option>
          {SEVERITIES.map((s) => (
            <option key={s} value={s}>
              {s}
            </option>
          ))}
        </select>
        <select
          aria-label="Check"
          className="max-w-56 rounded border bg-background px-1 py-0.5"
          value={check}
          onChange={(e) => setCheck(e.target.value)}
        >
          <option value="">All checks</option>
          {data?.checks.map((c) => (
            <option key={c.id} value={c.id}>
              {c.title} ({data.summary.byCheck[c.id] ?? 0})
            </option>
          ))}
        </select>
        <Button type="submit" variant="outline" size="xs">
          Refresh
        </Button>
        {scan.loading && <span className="text-muted-foreground">Checking…</span>}
      </form>
      {scan.error && (
        <p role="alert" className="border-b px-3 py-1.5 text-xs text-status-error">
          {scan.error}
        </p>
      )}
      {data && (
        <div aria-label="Summary" role="group" className="flex shrink-0 gap-1.5 border-b px-3 py-1.5 text-xs">
          {SEVERITIES.map((s) => (
            <button
              key={s}
              type="button"
              aria-pressed={severity === s}
              className={cn('rounded px-2 font-medium', SEVERITY_CLASS[s], severity === s && 'ring-2 ring-ring')}
              onClick={() => setSeverity(severity === s ? '' : s)}
            >
              {data.summary.bySeverity[s] ?? 0} {s}
            </button>
          ))}
        </div>
      )}
      {data && data.skipped.length > 0 && (
        <div role="status" className="shrink-0 border-b bg-status-warn/10 px-3 py-1.5 text-xs text-status-warn">
          Not checked: {data.skipped.join('; ')}
        </div>
      )}
      <div className="min-h-0 flex-1 overflow-auto">
        <table aria-label="Findings" className="w-full text-xs">
          <thead className="sticky top-0 bg-background text-left text-muted-foreground">
            <tr>
              {['Severity', 'Finding', 'Kind', 'Namespace', 'Object'].map((h) => (
                <th key={h} className="px-3 py-1 font-medium">
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {shown.slice(0, MAX_FINDINGS).map((f) => (
              <tr
                key={f.id}
                className={cn('cursor-default border-t hover:bg-accent/50', f.id === picked && 'bg-accent')}
                onClick={() => setPicked(f.id)}
              >
                <td className="px-3 py-1">
                  <span className={cn('rounded px-1.5', SEVERITY_CLASS[f.severity])}>{f.severity}</span>
                </td>
                <td className="px-3 py-1">
                  <button type="button" aria-pressed={f.id === picked} className="text-left underline-offset-2 hover:underline">
                    {f.title}
                  </button>
                </td>
                <td className="px-3 py-1">{f.kind}</td>
                <td className="px-3 py-1">{f.ref.namespace}</td>
                <td className="px-3 py-1">
                  <button
                    type="button"
                    aria-label={`Open ${f.kind} ${f.ref.name}`}
                    className="font-medium underline-offset-2 hover:underline"
                    onClick={(e) => {
                      e.stopPropagation()
                      openObject(paneId, f.ref)
                    }}
                  >
                    {f.ref.name}
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {shown.length > MAX_FINDINGS && (
          <p className="p-3 text-xs text-muted-foreground">
            Showing {MAX_FINDINGS} of {shown.length} findings; filter to see the rest.
          </p>
        )}
        {data && !scan.loading && shown.length === 0 && (
          <p className="p-6 text-center text-sm text-muted-foreground">No findings.</p>
        )}
      </div>
      {selected && (
        <FindingDetail
          key={`${selected.id}|${refresh}`}
          paneId={paneId}
          finding={selected}
          check={data?.checks.find((c) => c.id === selected.check)}
        />
      )}
    </div>
  )
}
