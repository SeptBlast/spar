import { LoaderCircle } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { isCancelled, toSparError } from '@/transport/transport'
import type { CloudCluster, CloudProvider, CloudScope, CloudStale } from '@/transport/types'
import { nextBatch } from './batch'
import { AWS_REGIONS } from './regions'

const PROVIDERS: Record<CloudProvider, { tab: string; cli: string; scope: string; scopes: string }> = {
  eks: { tab: 'AWS (EKS)', cli: 'aws', scope: 'profile', scopes: 'profiles' },
  gke: { tab: 'Google Cloud (GKE)', cli: 'gcloud', scope: 'project', scopes: 'projects' },
  aks: { tab: 'Azure (AKS)', cli: 'az', scope: 'subscription', scopes: 'subscriptions' },
}
const STATE_NOTE = { new: '', added: 'already added', changed: 'changed, adding updates it' }

/** What one provider tab holds. */
interface Tab {
  scopes: CloudScope[] | null
  picked: string[]
  /** EKS: also search each profile's default region. */
  defaultRegion: boolean
  regions: string[]
  clusters: CloudCluster[] | null
  stale: CloudStale[]
  messages: string[]
  selected: string[]
  outcome: string
}

const emptyTab: Tab = {
  scopes: null,
  picked: [],
  defaultRegion: true,
  regions: [],
  clusters: null,
  stale: [],
  messages: [],
  selected: [],
  outcome: '',
}

const toggle = (list: string[], v: string) => (list.includes(v) ? list.filter((x) => x !== v) : [...list, v])

let runs = 0

/**
 * CloudDialog discovers EKS, GKE and AKS clusters through the user's own CLIs
 * and adds the chosen ones as contexts (spec §6.3). Nothing runs until a
 * button is pressed, and nothing connects.
 */
export function CloudDialog({ onClose }: { onClose(): void }) {
  const transport = useTransport()
  const [provider, setProvider] = useState<CloudProvider>('eks')
  const [tabs, setTabs] = useState<Record<CloudProvider, Tab>>({ eks: emptyTab, gke: emptyTab, aks: emptyTab })
  const [busy, setBusy] = useState<string | null>(null)
  const run = useRef<string | null>(null)
  const stopped = useRef(false)

  const tab = tabs[provider]
  const info = PROVIDERS[provider]
  const patch = (p: CloudProvider, f: (t: Tab) => Partial<Tab>) =>
    setTabs((all) => ({ ...all, [p]: { ...all[p], ...f(all[p]) } }))

  const nextRun = () => {
    run.current = `cloud-${Date.now()}-${++runs}`
    return run.current
  }
  const cancel = () => {
    stopped.current = true
    if (run.current) void transport.call('CloudCancel', run.current).catch(() => {})
  }
  // Closing the dialog ends whatever is running.
  useEffect(
    () => () => {
      stopped.current = true
      if (run.current) void transport.call('CloudCancel', run.current).catch(() => {})
    },
    [transport],
  )

  const work = async (label: string, body: () => Promise<void>) => {
    stopped.current = false
    setBusy(label)
    try {
      await body()
    } finally {
      run.current = null
      setBusy(null)
    }
  }

  const listScopes = () =>
    work(`Listing ${info.scopes}…`, async () => {
      const p = provider
      patch(p, () => ({ messages: [] }))
      try {
        const r = await transport.call('CloudScopes', nextRun(), p)
        patch(p, () => ({ scopes: r.items, picked: r.items.filter((s) => s.default).map((s) => s.value), messages: r.warnings }))
      } catch (e) {
        if (!stopped.current) patch(p, () => ({ messages: [toSparError(e).message] }))
      }
    })

  const regions = provider === 'eks' ? [...(tab.defaultRegion ? [''] : []), ...tab.regions] : ['']
  const targets = (tab.picked.length ? tab.picked : ['']).flatMap((scope) => regions.map((region) => ({ scope, region })))

  const discover = () =>
    work('Searching…', async () => {
      const p = provider
      patch(p, () => ({ clusters: [], stale: [], messages: [], selected: [], outcome: '' }))
      for (const [i, t] of targets.entries()) {
        if (stopped.current) break
        const where = [t.scope || `default ${info.scope}`, t.region].filter(Boolean).join(', ')
        setBusy(`Searching ${i + 1} of ${targets.length}: ${where}…`)
        try {
          const r = await transport.call('CloudDiscover', { id: nextRun(), provider: p, ...t })
          patch(p, (old) => ({
            // The default region may also have been ticked: keep one row each.
            clusters: [...new Map([...(old.clusters ?? []), ...r.clusters].map((c) => [c.key, c])).values()],
            stale: [...new Map([...old.stale, ...r.stale].map((s) => [s.context, s])).values()],
            messages: [...old.messages, ...r.warnings.map((w) => `${where}: ${w}`)],
          }))
        } catch (e) {
          if (stopped.current) break
          const err = toSparError(e)
          patch(p, (old) => ({ messages: [...old.messages, `${where}: ${err.message}`] }))
          if (err.code === 'unavailable') break
        }
      }
      if (stopped.current) patch(p, (old) => ({ messages: [...old.messages, 'Cancelled.'] }))
    })

  const add = () =>
    work('Adding…', async () => {
      const p = provider
      try {
        const r = await transport.call('CloudAdd', { id: nextRun(), keys: tab.selected })
        const added = new Map(r.added.map((a) => [a.key, a.context]))
        const names = new Map((tab.clusters ?? []).map((c) => [c.key, c.name]))
        patch(p, (old) => ({
          clusters:
            old.clusters?.map((c) =>
              added.has(c.key)
                ? { ...c, state: 'added', context: added.get(c.key)!, changes: undefined, credentialChange: false }
                : c,
            ) ?? null,
          selected: [],
          messages: r.failed.map((f) => `${names.get(f.key) ?? f.key}: ${f.error}`),
          outcome: `Added or updated ${r.added.length} of ${old.selected.length}. Connect from the cluster list when you want to.`,
        }))
      } catch (e) {
        if (isCancelled(e)) patch(p, () => ({ messages: [], outcome: 'Nothing was added.' }))
        else if (!stopped.current) patch(p, () => ({ messages: [toSparError(e).message], outcome: '' }))
      }
    })

  const remove = (s: CloudStale) =>
    work('Removing…', async () => {
      const p = provider
      try {
        await transport.call('DeleteContext', s.path, s.context)
        patch(p, (old) => ({ stale: old.stale.filter((x) => x.context !== s.context) }))
      } catch (e) {
        patch(p, (old) => ({ messages: [...old.messages, toSparError(e).message] }))
      }
    })

  // Rows that need a deliberate tick: the same cluster found twice (two
  // profiles), or a change of the credentials an existing context uses.
  const found = tab.clusters ?? []
  const twice = new Set(found.map((c) => c.id).filter((id, i, ids) => ids.indexOf(id) !== i))
  const selectable = found.filter((c) => !c.unsupported && !c.credentialChange && !twice.has(c.id) && c.state !== 'added')
  // Only what one confirmation can show; adding them brings up the next ones.
  const batch = nextBatch(selectable)
  const [region, setRegion] = useState('')
  const addRegion = () => {
    const r = region.trim()
    if (r) patch('eks', (t) => ({ regions: t.regions.includes(r) ? t.regions : [...t.regions, r] }))
    setRegion('')
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent className="flex max-h-[85vh] flex-col sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Connect cloud account</DialogTitle>
          <DialogDescription>
            Spar runs your own <code>{info.cli}</code> command, only when you press a button here. It writes contexts to
            ~/.spar/kubeconfigs without storing tokens, and connects to nothing.
          </DialogDescription>
        </DialogHeader>
        <Tabs value={provider} onValueChange={(v) => setProvider(v as CloudProvider)}>
          <TabsList aria-label="Cloud provider">
            {Object.entries(PROVIDERS).map(([id, p]) => (
              <TabsTrigger key={id} value={id} disabled={!!busy && id !== provider}>
                {p.tab}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>

        <div className="grid min-h-0 flex-1 gap-3 overflow-y-auto text-xs">
          <fieldset disabled={!!busy} className="grid gap-1">
            <legend className="font-semibold capitalize">{info.scopes}</legend>
            {tab.scopes === null ? (
              <p className="text-muted-foreground">
                Discover searches the default {info.scope}, or list the {info.scopes} to choose.
              </p>
            ) : tab.scopes.length === 0 ? (
              <p className="text-muted-foreground">No {info.scopes} found.</p>
            ) : (
              <ul className="max-h-28 overflow-y-auto">
                {tab.scopes.map((s) => (
                  <li key={s.value}>
                    <Check
                      checked={tab.picked.includes(s.value)}
                      onChange={() => patch(provider, (t) => ({ picked: toggle(t.picked, s.value) }))}
                    >
                      {s.label}
                      {s.default && <span className="text-muted-foreground"> (default)</span>}
                    </Check>
                  </li>
                ))}
              </ul>
            )}
            <div>
              <Button variant="outline" size="sm" onClick={() => void listScopes()}>
                List {info.scopes}
              </Button>
            </div>
          </fieldset>

          {provider === 'eks' && (
            <fieldset disabled={!!busy} className="grid gap-1">
              <legend className="font-semibold">Regions</legend>
              <Check checked={tab.defaultRegion} onChange={() => patch('eks', (t) => ({ defaultRegion: !t.defaultRegion }))}>
                The profile’s default region
              </Check>
              <ul className="grid max-h-28 grid-cols-3 overflow-y-auto">
                {[...AWS_REGIONS, ...tab.regions.filter((r) => !AWS_REGIONS.includes(r))].map((r) => (
                  <li key={r}>
                    <Check checked={tab.regions.includes(r)} onChange={() => patch('eks', (t) => ({ regions: toggle(t.regions, r) }))}>
                      {r}
                    </Check>
                  </li>
                ))}
              </ul>
              <div className="flex items-center gap-2">
                <input
                  aria-label="Other region"
                  placeholder="Other region"
                  value={region}
                  onChange={(e) => setRegion(e.target.value)}
                  onKeyDown={(e) => e.key === 'Enter' && addRegion()}
                  className="h-7 rounded-md border border-input bg-transparent px-2"
                />
                <Button variant="outline" size="sm" disabled={!region.trim()} onClick={addRegion}>
                  Add region
                </Button>
              </div>
            </fieldset>
          )}

          <div className="flex items-center gap-2">
            <Button size="sm" disabled={!!busy || targets.length === 0} onClick={() => void discover()}>
              Discover
            </Button>
            {busy && (
              <>
                <span role="status" className="flex items-center gap-1 text-muted-foreground">
                  <LoaderCircle aria-hidden className="size-3 animate-spin" />
                  {busy}
                </span>
                <Button variant="outline" size="sm" onClick={cancel}>
                  Cancel
                </Button>
              </>
            )}
          </div>

          {tab.messages.length > 0 && (
            <ul role="alert" className="grid gap-1 break-words text-destructive">
              {tab.messages.map((m, i) => (
                <li key={i}>{m}</li>
              ))}
            </ul>
          )}

          {tab.clusters !== null && (
            <section aria-label="Discovered clusters" className="grid gap-1">
              {tab.clusters.length === 0 ? (
                !busy && <p className="text-muted-foreground">No clusters found.</p>
              ) : (
                <>
                  <Check
                    checked={batch.length > 0 && batch.every((c) => tab.selected.includes(c.key))}
                    disabled={!!busy || batch.length === 0}
                    onChange={(on) => patch(provider, () => ({ selected: on ? batch.map((c) => c.key) : [] }))}
                  >
                    <span className="font-semibold">
                      {batch.length < selectable.length ? `Select next ${batch.length} of ${selectable.length}` : 'Select all'}
                    </span>
                  </Check>
                  <ul className="grid gap-1">
                    {tab.clusters.map((c) => (
                      <li key={c.key}>
                        <Check
                          checked={tab.selected.includes(c.key)}
                          disabled={!!busy || !!c.unsupported}
                          onChange={() => patch(provider, (t) => ({ selected: toggle(t.selected, c.key) }))}
                        >
                          <span className="font-medium">{c.name}</span>{' '}
                          <span className="text-muted-foreground">
                            {[c.location, c.resourceGroup, c.scope].filter(Boolean).join(' · ')}
                            {STATE_NOTE[c.state] && ` · ${STATE_NOTE[c.state]}`}
                          </span>
                        </Check>
                        {c.unsupported && <p className="pl-5 text-status-warn">{c.unsupported}</p>}
                        {twice.has(c.id) && <p className="pl-5 text-status-warn">Found more than once: pick one.</p>}
                        {c.changes?.map((change) => (
                          <p key={change} className="pl-5 break-all text-status-warn">
                            {change}
                          </p>
                        ))}
                      </li>
                    ))}
                  </ul>
                </>
              )}
              <div>
                <Button size="sm" disabled={!!busy || tab.selected.length === 0} onClick={() => void add()}>
                  Add selected ({tab.selected.length})
                </Button>
              </div>
              {tab.outcome && <p role="status">{tab.outcome}</p>}
            </section>
          )}

          {tab.stale.length > 0 && (
            <section aria-label="No longer found" className="grid gap-1">
              <h3 className="font-semibold">Added earlier, not found now</h3>
              <ul className="grid gap-1">
                {tab.stale.map((s) => (
                  <li key={s.context} className="flex items-center gap-2">
                    <span className="min-w-0 truncate" title={s.context}>
                      {s.context}
                    </span>
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={!!busy}
                      aria-label={`Remove context ${s.context}`}
                      onClick={() => void remove(s)}
                    >
                      Remove
                    </Button>
                  </li>
                ))}
              </ul>
            </section>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}

function Check({
  checked,
  disabled,
  onChange,
  children,
}: {
  checked: boolean
  disabled?: boolean
  onChange(on: boolean): void
  children: React.ReactNode
}) {
  return (
    <label className="flex items-start gap-2 py-0.5">
      <input type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span className="min-w-0 break-all">{children}</span>
    </label>
  )
}
