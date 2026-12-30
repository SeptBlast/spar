import { useState, type FormEvent } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useHelmCall } from '@/features/helm/useHelmCall'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { cn } from '@/lib/utils'
import { usePane } from '@/state/panes'
import type { SeverityCounts, TrivyReport, TrivyReportType } from '@/transport/types'
import { ReportItems } from './ReportItems'
import { openObject } from './openObject'
import { COUNT_KEYS, groupReports, SEVERITY_CLASS } from './severity'

const TYPE_LABEL: Record<TrivyReportType, string> = {
  vulnerability: 'Vulnerabilities',
  'config-audit': 'Configuration audit',
  'exposed-secret': 'Exposed secrets',
  'rbac-assessment': 'RBAC assessment',
}

/** The most groups drawn at once; the namespace filter reaches the rest. */
export const MAX_GROUPS = 500

/** The kinds a report's workload can be linked to. */
const WORKLOAD_GVR: Record<string, { group: string; version: string; resource: string }> = {
  Pod: { group: '', version: 'v1', resource: 'pods' },
  Deployment: { group: 'apps', version: 'v1', resource: 'deployments' },
  StatefulSet: { group: 'apps', version: 'v1', resource: 'statefulsets' },
  DaemonSet: { group: 'apps', version: 'v1', resource: 'daemonsets' },
  ReplicaSet: { group: 'apps', version: 'v1', resource: 'replicasets' },
  Job: { group: 'batch', version: 'v1', resource: 'jobs' },
  CronJob: { group: 'batch', version: 'v1', resource: 'cronjobs' },
  Role: { group: 'rbac.authorization.k8s.io', version: 'v1', resource: 'roles' },
}

export function Counts({ counts }: { counts: SeverityCounts }) {
  return (
    <span className="flex gap-1">
      {COUNT_KEYS.filter((k) => counts[k] > 0).map((k) => (
        <span key={k} className={cn('rounded px-1.5', SEVERITY_CLASS[k])}>
          {counts[k]} {k}
        </span>
      ))}
    </span>
  )
}

/**
 * Security ▸ Vulnerabilities (spec §6.9): the Trivy Operator's reports, per
 * workload or per image, with a drill-down into one report. Spar runs no
 * scanner.
 */
export default function VulnerabilitiesView({ paneId }: { paneId: string }) {
  const transport = useTransport()
  const cluster = usePaneCluster(paneId)
  const namespaces = usePane(paneId)?.namespaces
  const [namespace, setNamespace] = useState(namespaces?.length === 1 ? namespaces[0] : '')
  const [typed, setTyped] = useState(namespace)
  const [refresh, setRefresh] = useState(0)
  const [type, setType] = useState<TrivyReportType>('vulnerability')
  const [by, setBy] = useState<'workload' | 'image'>('workload')
  const [open, setOpen] = useState<string | null>(null)
  const [report, setReport] = useState<TrivyReport | null>(null)
  const load = useHelmCall(
    cluster ? () => transport.call('SecurityReports', cluster, namespace) : null,
    [cluster, namespace, refresh],
  )
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setNamespace(typed.trim())
    setReport(null)
    setRefresh((n) => n + 1)
  }
  const data = load.data
  const types = data?.types ?? []
  const shownType = types.includes(type) ? type : types[0]
  const byImage = shownType === 'vulnerability' && by === 'image'
  const groups = groupReports(
    (data?.reports ?? []).filter((r) => r.type === shownType),
    byImage ? 'image' : 'workload',
  )

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <form onSubmit={submit} className="flex h-9 shrink-0 items-center gap-2 border-b px-3 text-xs">
        <span className="font-semibold">Vulnerabilities</span>
        <Input
          aria-label="Report namespace"
          placeholder="All namespaces"
          className="h-6 w-40 text-xs"
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
        {types.length > 0 && (
          <select
            aria-label="Report type"
            className="rounded border bg-background px-1 py-0.5"
            value={shownType}
            onChange={(e) => {
              setType(e.target.value as TrivyReportType)
              setOpen(null)
              setReport(null)
            }}
          >
            {types.map((t) => (
              <option key={t} value={t}>
                {TYPE_LABEL[t]}
              </option>
            ))}
          </select>
        )}
        {shownType === 'vulnerability' && (
          <select
            aria-label="Group by"
            className="rounded border bg-background px-1 py-0.5"
            value={by}
            onChange={(e) => {
              setBy(e.target.value as 'workload' | 'image')
              setOpen(null)
            }}
          >
            <option value="workload">Per workload</option>
            <option value="image">Per image</option>
          </select>
        )}
        <Button type="submit" variant="outline" size="xs">
          Refresh
        </Button>
        {load.loading && <span className="text-muted-foreground">Loading…</span>}
      </form>
      {load.error && (
        <p role="alert" className="border-b px-3 py-1.5 text-xs text-status-error">
          {load.error}
        </p>
      )}
      {data && data.skipped.length > 0 && (
        <div role="status" className="shrink-0 border-b bg-status-warn/10 px-3 py-1.5 text-xs text-status-warn">
          Not fully read: {data.skipped.join('; ')}
        </div>
      )}
      <div className="min-h-0 flex-1 overflow-auto text-xs">
        {data && types.length === 0 && (
          <p className="p-6 text-center text-sm text-muted-foreground">
            This cluster serves no Trivy Operator reports. Spar runs no scanner of its own.
          </p>
        )}
        {data && !load.loading && types.length > 0 && groups.length === 0 && (
          <p className="p-6 text-center text-sm text-muted-foreground">No reports.</p>
        )}
        <ul aria-label="Scanned">
          {groups.slice(0, MAX_GROUPS).map((g) => {
            const gvr = WORKLOAD_GVR[g.kind]
            return (
              <li key={g.key} className="border-b">
                <div className="flex items-center gap-2 px-3 py-1">
                  <button
                    type="button"
                    aria-expanded={open === g.key}
                    className="min-w-0 flex-1 truncate text-left font-medium"
                    onClick={() => setOpen(open === g.key ? null : g.key)}
                  >
                    {g.kind ? `${g.namespace}/${g.kind}/${g.name}` : g.name}
                  </button>
                  <Counts counts={g.counts} />
                  {gvr && cluster && (
                    <Button
                      variant="ghost"
                      size="xs"
                      aria-label={`Open ${g.kind} ${g.name}`}
                      onClick={() => openObject(paneId, { cluster, gvr, namespace: g.namespace, name: g.name })}
                    >
                      Open
                    </Button>
                  )}
                </div>
                {open === g.key && (
                  <ul className="pb-1">
                    {g.reports.map((r) => (
                      <li key={`${r.ref.namespace}/${r.ref.name}`}>
                        <button
                          type="button"
                          aria-pressed={report === r}
                          className={cn('flex w-full items-center gap-2 px-6 py-0.5 text-left', report === r && 'bg-accent')}
                          onClick={() => setReport(r)}
                        >
                          <span className="min-w-0 flex-1 truncate">
                            {byImage
                              ? `${r.ref.namespace}/${r.workloadKind}/${r.workloadName} · ${r.container}`
                              : [r.container, r.image].filter(Boolean).join(' · ') || r.ref.name}
                          </span>
                          <Counts counts={r.counts} />
                        </button>
                      </li>
                    ))}
                  </ul>
                )}
              </li>
            )
          })}
        </ul>
        {groups.length > MAX_GROUPS && (
          <p className="p-3 text-muted-foreground">
            Showing the worst {MAX_GROUPS} of {groups.length}; choose a namespace to see the rest.
          </p>
        )}
      </div>
      {report && <ReportItems key={`${report.ref.namespace}/${report.ref.name}|${refresh}`} report={report} />}
    </div>
  )
}
