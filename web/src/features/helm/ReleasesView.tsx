import { useState, type FormEvent } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { formatAbsolute } from '@/lib/time'
import { usePane } from '@/state/panes'
import { useHelm } from './helmStore'
import { ReleaseDetail } from './ReleaseDetail'
import { useHelmCall } from './useHelmCall'

/**
 * Helm ▸ Releases (spec §5.4): the latest revision of every release, in all
 * namespaces or one, read from the cluster's release Secrets when the view
 * opens, on Refresh and after every Helm action.
 */
export default function ReleasesView({ paneId }: { paneId: string }) {
  const cluster = usePaneCluster(paneId)
  const selected = useHelm((s) => s.selected[paneId])
  const select = useHelm((s) => s.select)
  if (!cluster) return null
  if (selected?.cluster === cluster)
    return <ReleaseDetail key={JSON.stringify(selected)} release={selected} onBack={() => select(paneId, null)} />
  return <ReleaseList key={cluster} paneId={paneId} cluster={cluster} />
}

function ReleaseList({ paneId, cluster }: { paneId: string; cluster: string }) {
  const transport = useTransport()
  const version = useHelm((s) => s.version)
  const select = useHelm((s) => s.select)
  const namespaces = usePane(paneId)?.namespaces
  const [namespace, setNamespace] = useState(namespaces?.length === 1 ? namespaces[0] : '')
  const [typed, setTyped] = useState(namespace)
  const [refresh, setRefresh] = useState(0)
  const releases = useHelmCall(
    () => transport.call('HelmReleases', cluster, namespace),
    [cluster, namespace, version, refresh],
  )
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setNamespace(typed.trim())
    setRefresh((n) => n + 1)
  }
  const rows = releases.data ?? []

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <form onSubmit={submit} className="flex h-9 shrink-0 items-center gap-2 border-b px-3 text-xs">
        <span className="font-semibold">Helm releases</span>
        <Input
          aria-label="Release namespace"
          placeholder="All namespaces"
          className="h-6 w-48 text-xs"
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
        <Button type="submit" variant="outline" size="xs">
          Refresh
        </Button>
        {releases.loading && <span className="text-muted-foreground">Loading…</span>}
      </form>
      {releases.error && (
        <p role="alert" className="border-b px-3 py-1.5 text-xs text-status-error">
          {releases.error}
        </p>
      )}
      <div className="min-h-0 flex-1 overflow-auto">
        <table aria-label="Helm releases" className="w-full text-xs">
          <thead className="sticky top-0 bg-background text-left text-muted-foreground">
            <tr>
              {['Namespace', 'Name', 'Status', 'Chart', 'App version', 'Revision', 'Updated'].map((h) => (
                <th key={h} className="px-3 py-1 font-medium">
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => {
              const open = () => select(paneId, { cluster, namespace: r.namespace, name: r.name })
              return (
                <tr key={`${r.namespace}/${r.name}`} className="cursor-default border-t hover:bg-accent/50" onClick={open}>
                  <td className="px-3 py-1">{r.namespace}</td>
                  <td className="px-3 py-1">
                    <button
                      type="button"
                      className="font-medium underline-offset-2 hover:underline"
                      onClick={(e) => {
                        e.stopPropagation()
                        open()
                      }}
                    >
                      {r.name}
                    </button>
                  </td>
                  <td className="px-3 py-1">{r.status}</td>
                  <td className="px-3 py-1">
                    {r.chart} {r.chartVersion}
                  </td>
                  <td className="px-3 py-1">{r.appVersion}</td>
                  <td className="px-3 py-1">{r.revision}</td>
                  <td className="px-3 py-1">{formatAbsolute(new Date(r.updated))}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
        {!releases.loading && !releases.error && rows.length === 0 && (
          <p className="p-6 text-center text-sm text-muted-foreground">No Helm releases found.</p>
        )}
      </div>
    </div>
  )
}
