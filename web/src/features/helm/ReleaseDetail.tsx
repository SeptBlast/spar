import { ChevronLeft } from 'lucide-react'
import { useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { useEditorTheme } from '@/features/editor/theme'
import { Editor } from '@/lib/monaco'
import { formatAbsolute } from '@/lib/time'
import { useHelm, type ReleaseKey } from './helmStore'
import { ObjectChanges, YamlDiff } from './ObjectChanges'
import { useHelmCall } from './useHelmCall'

function ReadOnlyYaml({ label, value }: { label: string; value: string }) {
  const theme = useEditorTheme()
  return (
    <div role="group" aria-label={label} className="min-h-40 flex-1 overflow-hidden rounded border">
      <Editor
        value={value}
        language="yaml"
        theme={theme}
        options={{ readOnly: true, automaticLayout: true, minimap: { enabled: false }, scrollBeyondLastLine: false, fontSize: 12 }}
      />
    </div>
  )
}

/** One release: overview, values, manifest, history, upgrade and uninstall. */
export function ReleaseDetail({ release, onBack }: { release: ReleaseKey; onBack(): void }) {
  const transport = useTransport()
  const version = useHelm((s) => s.version)
  const open = useHelm((s) => s.open)
  const { readOnly } = useClusterGuards(release.cluster)
  const { cluster, namespace, name } = release
  const [tab, setTab] = useState('overview')
  const [refresh, setRefresh] = useState(0)
  const [diff, setDiff] = useState<{ from: number; to: number } | null>(null)
  const detail = useHelmCall(
    () => transport.call('HelmRelease', cluster, namespace, name, 0),
    [cluster, namespace, name, version, refresh],
  )
  const history = useHelmCall(
    tab === 'history' ? () => transport.call('HelmHistory', cluster, namespace, name) : null,
    [cluster, namespace, name, version, refresh],
  )
  const d = detail.data
  const revisions = history.data ?? []
  const latest = revisions[0]?.revision

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-9 shrink-0 items-center gap-2 border-b px-2 text-xs">
        <Button variant="ghost" size="xs" onClick={onBack}>
          <ChevronLeft aria-hidden />
          Releases
        </Button>
        <span className="truncate font-semibold">
          {namespace}/{name}
        </span>
        <span className="ml-auto flex gap-1">
          <Button variant="outline" size="xs" onClick={() => setRefresh((n) => n + 1)}>
            Refresh
          </Button>
          <GuardedButton size="xs" readOnly={readOnly} onClick={() => open({ kind: 'upgrade', release })}>
            Upgrade…
          </GuardedButton>
          <GuardedButton size="xs" variant="destructive" readOnly={readOnly} onClick={() => open({ kind: 'uninstall', release })}>
            Uninstall…
          </GuardedButton>
        </span>
      </div>
      {detail.error && (
        <p role="alert" className="border-b px-3 py-1.5 text-xs text-status-error">
          {detail.error}
        </p>
      )}
      {!d ? (
        detail.loading && <p className="p-3 text-xs text-muted-foreground">Loading release…</p>
      ) : (
        <Tabs value={tab} onValueChange={setTab} className="min-h-0 flex-1 p-2">
          <TabsList>
            <TabsTrigger value="overview">Overview</TabsTrigger>
            <TabsTrigger value="values">Values</TabsTrigger>
            <TabsTrigger value="manifest">Manifest</TabsTrigger>
            <TabsTrigger value="history">History</TabsTrigger>
          </TabsList>
          <TabsContent value="overview" className="overflow-auto text-sm">
            <dl className="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1">
              <dt className="text-muted-foreground">Status</dt>
              <dd>{d.status}</dd>
              <dt className="text-muted-foreground">Chart</dt>
              <dd>
                {d.chart} {d.chartVersion}
              </dd>
              <dt className="text-muted-foreground">App version</dt>
              <dd>{d.appVersion || '-'}</dd>
              <dt className="text-muted-foreground">Revision</dt>
              <dd>{d.revision}</dd>
              <dt className="text-muted-foreground">Updated</dt>
              <dd>{formatAbsolute(new Date(d.updated))}</dd>
              <dt className="text-muted-foreground">Description</dt>
              <dd>{d.description}</dd>
            </dl>
            <h3 className="mt-3 mb-1 text-xs font-semibold text-muted-foreground">Notes</h3>
            <pre className="rounded border p-2 font-mono text-xs whitespace-pre-wrap">{d.notes || 'No notes.'}</pre>
          </TabsContent>
          <TabsContent value="values" className="flex min-h-0 flex-col gap-2">
            <h3 className="text-xs font-semibold text-muted-foreground">Set by you</h3>
            <ReadOnlyYaml label="User values" value={d.values} />
            <h3 className="text-xs font-semibold text-muted-foreground">Computed</h3>
            <ReadOnlyYaml label="Computed values" value={d.computedValues} />
          </TabsContent>
          <TabsContent value="manifest" className="flex min-h-0 flex-col gap-2">
            <p className="text-xs text-muted-foreground">Secret values are masked.</p>
            <ReadOnlyYaml label="Manifest" value={d.manifest} />
          </TabsContent>
          <TabsContent value="history" className="overflow-auto">
            {history.error && (
              <p role="alert" className="text-xs text-status-error">
                {history.error}
              </p>
            )}
            <table aria-label="Revisions" className="w-full text-xs">
              <thead className="text-left text-muted-foreground">
                <tr>
                  <th>Revision</th>
                  <th>Status</th>
                  <th>Chart</th>
                  <th>Updated</th>
                  <th>Description</th>
                  <th>
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {revisions.map((r, i) => {
                  // The latest is compared with the one before it.
                  const other = r.revision === latest ? revisions[i + 1]?.revision : latest
                  return (
                    <tr key={r.revision} className="border-t">
                      <td>{r.revision}</td>
                      <td>{r.status}</td>
                      <td>
                        {r.chart} {r.chartVersion}
                      </td>
                      <td>{formatAbsolute(new Date(r.updated))}</td>
                      <td>{r.description}</td>
                      <td className="flex justify-end gap-1 py-0.5">
                        {other !== undefined && latest !== undefined && (
                          <Button
                            variant="outline"
                            size="xs"
                            aria-label={`Diff revision ${r.revision}`}
                            onClick={() =>
                              setDiff(r.revision === latest ? { from: other, to: latest } : { from: r.revision, to: latest })
                            }
                          >
                            Diff
                          </Button>
                        )}
                        {r.revision !== latest && (
                          <GuardedButton
                            variant="outline"
                            size="xs"
                            readOnly={readOnly}
                            aria-label={`Roll back to revision ${r.revision}`}
                            onClick={() => open({ kind: 'rollback', release, revision: r.revision })}
                          >
                            Rollback…
                          </GuardedButton>
                        )}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </TabsContent>
        </Tabs>
      )}
      {diff && <DiffDialog release={release} from={diff.from} to={diff.to} onClose={() => setDiff(null)} />}
    </div>
  )
}

function DiffDialog({ release, from, to, onClose }: { release: ReleaseKey; from: number; to: number; onClose(): void }) {
  const transport = useTransport()
  const diff = useHelmCall(
    () => transport.call('HelmDiffRevisions', release.cluster, release.namespace, release.name, from, to),
    [release, from, to],
  )
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-5xl">
        <DialogHeader>
          <DialogTitle>
            {release.name}: revision {from} to {to}
          </DialogTitle>
          <DialogDescription>User values, then the rendered objects. Secret values are masked.</DialogDescription>
        </DialogHeader>
        {diff.error && (
          <p role="alert" className="text-sm text-status-error">
            {diff.error}
          </p>
        )}
        {diff.data && (
          <>
            <YamlDiff label="Values diff" original={diff.data.fromValues} modified={diff.data.toValues} />
            <ObjectChanges changes={diff.data.changes ?? []} />
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
