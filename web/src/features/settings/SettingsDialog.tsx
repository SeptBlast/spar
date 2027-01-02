import { ArrowDown, ArrowUp, X } from 'lucide-react'
import { useEffect, useId, useState, type ReactNode } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { FONT_SCALE_MAX, FONT_SCALE_MIN, THEMES, useTheme } from '@/features/theme/theme'
import { useClusterListPrefs, type ClusterSort } from '@/features/catalog/listPrefs'
import { DiagnosticsSettings } from '@/features/diagnostics/DiagnosticsSettings'
import { UpdateSettings } from '@/features/updates/UpdateSettings'
import { isCancelled, toSparError } from '@/transport/transport'
import type { AIPolicy, ClusterTags, Settings } from '@/transport/types'
import { AITab } from './AITab'
import { fromForm, keyOrigin, toForm, withoutKey, withStored, type AIKeys } from './aiSettings'
import { useAppSettings } from './appSettings'
import { boundTo, keyByContext } from './clusterTags'
import { ConfigErrorNotice } from './ConfigErrorNotice'
import { KubeconfigEditor } from './KubeconfigEditor'
import { MetricsSettings } from './MetricsSettings'
import {
  addDropped,
  cleanSource,
  DROP_REASONS,
  needsSecret,
  originOf,
  sameContext,
  typedSecret,
  type DroppedSecret,
  type TypedSecret,
} from './metricsSource'
import { ClusterPriceSettings } from './PriceSettings'
import { costsOfDraft, draftOf, type PriceDraft } from './priceDraft'

const NO_TAGS: ClusterTags = { production: false, readOnly: false }

function NumberField({
  label,
  value,
  onChange,
  hint,
}: {
  label: string
  value: number
  onChange(v: number): void
  hint: string
}) {
  const hintId = useId()
  return (
    <div className="grid gap-1">
      <label className="grid gap-1">
        <span className="font-medium">{label}</span>
        <input
          type="number"
          aria-describedby={hintId}
          className="w-40 rounded border bg-background px-2 py-1"
          value={Number.isFinite(value) ? value : ''}
          onChange={(e) => onChange(e.target.valueAsNumber)}
        />
      </label>
      <span id={hintId} className="text-muted-foreground">
        {hint}
      </span>
    </div>
  )
}

function TextField({ label, value, onChange, hint }: { label: string; value: string; onChange(v: string): void; hint: string }) {
  const hintId = useId()
  return (
    <div className="grid gap-1">
      <label className="grid gap-1">
        <span className="font-medium">{label}</span>
        <input
          aria-describedby={hintId}
          className="w-80 rounded border bg-background px-2 py-1 font-mono"
          value={value}
          onChange={(e) => onChange(e.target.value.trim())}
        />
      </label>
      <span id={hintId} className="text-muted-foreground">
        {hint}
      </span>
    </div>
  )
}

// A tab's content. The tab panel around it is the scroll container (see the
// Tabs className): a flex-1 panel needs min-h-0 to shrink below its content.
function Section({ children }: { children: ReactNode }) {
  return <div className="grid content-start gap-3 p-1 text-xs">{children}</div>
}

/** An edited cluster price form (null: use the default prices) and the context it was made for. */
interface PriceEdit {
  /** The cluster ID then; all there is to know an entry without a context by. */
  id: string
  file?: string
  name?: string
  draft: PriceDraft | null
}

/** Price edits are kept by context: an ID can pass to another one. */
const priceKey = (id: string, file?: string, name?: string) => (name === undefined ? id : `${file}\n${name}`)

/**
 * SettingsDialog (⌘, and the palette, spec §6.7): General (theme and
 * intervals), Kubeconfig sources, Clusters (tags, colour and AI policy), Hotbar, Prices
 * (for the Cost view), AI (providers) and Kubeconfig files (the KubeconfigEditor). The theme applies at once and is
 * kept with the workspace; everything else is saved with SaveSettings,
 * which validates and applies it live.
 */
export function SettingsDialog({
  open,
  onOpenChange,
  initialFile,
  initialTab,
  initialCluster,
}: {
  open: boolean
  onOpenChange(open: boolean): void
  /** Open on the Kubeconfig files tab with this file in the editor. */
  initialFile?: string
  initialTab?: 'prices'
  /** The cluster the Prices tab opens on. */
  initialCluster?: string
}) {
  const t = useTransport()
  const clusters = useClusterStore()
  const infos = useStore(clusters, (s) => s.clusters)
  const theme = useTheme((s) => s.theme)
  const fontScale = useTheme((s) => s.fontScale)
  const listSort = useClusterListPrefs((s) => s.sort)
  const hideUnreachable = useClusterListPrefs((s) => s.hideUnreachable)
  const [settings, setSettings] = useState<Settings | null>(null)
  const [sourcesText, setSourcesText] = useState('')
  // null until edited: stored prices are sent back as they are.
  const [priceDraft, setPriceDraft] = useState<PriceDraft | null>(null)
  const [priced, setPriced] = useState(initialCluster ?? '')
  // Edited cluster prices only, by priceKey.
  const [priceEdits, setPriceEdits] = useState<Record<string, PriceEdit>>({})
  const [files, setFiles] = useState<string[]>([])
  const [file, setFile] = useState<string | null>(initialFile ?? null)
  // Unsaved kubeconfig edits: switching file or closing asks first.
  const [fileDirty, setFileDirty] = useState(false)
  const [pending, setPending] = useState<(() => void) | null>(null)
  const guard = (action: () => void) => (fileDirty ? setPending(() => action) : action())
  const close = (o: boolean) => (o ? onOpenChange(true) : guard(() => onOpenChange(false)))
  const [error, setError] = useState<string | null>(null)
  // The last Save found that cluster IDs had moved.
  const [moved, setMoved] = useState(false)
  const [saving, setSaving] = useState(false)
  // Typed metrics secrets by cluster ID, until Save stores them. Never read
  // back. A context change can give an ID to another cluster, so it drops them,
  // and the backend checks each still belongs to what it was typed for. What is
  // not stored stays listed, and keeps the dialog open.
  const [secrets, setSecrets] = useState<{
    values: Record<string, TypedSecret>
    dropped: DroppedSecret[]
    /** The last Save stored the settings but left secrets behind. */
    saved: boolean
  }>({ values: {}, dropped: [], saved: false })
  // The AI settings are edited by row, and typed keys are kept by it until
  // Save or Test stores them.
  const [aiForm, setAIForm] = useState(toForm)
  const [aiKeys, setAIKeys] = useState<AIKeys>({})
  // A Test or Remove key is running. Kept here: it outlives the AI tab, and
  // Save must not overlap it.
  const [aiBusy, setAIBusy] = useState(false)
  // The settings as loaded, for what the backend can already say about them.
  const [stored, setStored] = useState<Settings | null>(null)

  useEffect(() => {
    if (!open) return
    let cancelled = false
    // The file list is optional: Settings still opens without it.
    Promise.all([t.call('GetSettings'), t.call('ListKubeconfigFiles').catch(() => [] as string[])]).then(
      ([s, f]) => {
        if (cancelled) return
        setSettings(s)
        setStored(s)
        setMoved(false)
        setSecrets({ values: {}, dropped: [], saved: false })
        setAIForm(toForm(s.ai))
        setAIKeys({})
        setSourcesText(s.kubeconfigSources.join('\n'))
        setFiles(f ?? [])
      },
      (e: unknown) => {
        if (!cancelled) setError(toSparError(e).message)
      },
    )
    return () => {
      cancelled = true
    }
  }, [open, t])

  // A hand-written entry has no context until one takes its ID, and Spar binds
  // it to that one: read it again once the list shows the ID.
  const appeared = Object.entries(settings?.clusters ?? {})
    .flatMap(([id, tags]) => (tags.context === undefined && infos.some((c) => c.id === id) ? [id] : []))
    .join('\n')
  useEffect(() => {
    if (!appeared) return
    let cancelled = false
    t.call('GetSettings').then(
      (fresh) => {
        if (cancelled) return
        const bind = (s: Settings | null) => {
          if (!s) return s
          const tags = { ...s.clusters }
          for (const id of appeared.split('\n')) {
            const now = fresh.clusters[id]
            if (tags[id] && tags[id].context === undefined && now?.context !== undefined) tags[id] = now
          }
          return { ...s, clusters: tags }
        }
        setSettings(bind)
        setStored(bind)
      },
      (e: unknown) => {
        if (!cancelled) setError(toSparError(e).message)
      },
    )
    return () => {
      cancelled = true
    }
  }, [appeared, t])

  // A kubeconfig edit moves cluster tags and hotbar slots on disk: take the
  // new ones, so a later Save does not write back the old snapshot.
  const refreshContexts = async (renamed?: { file: string; from: string; to: string }) => {
    // First: nothing typed for an old ID may be saved against a new one. A
    // renamed context is listed by its new name, so typing it again clears it.
    setSecrets((s) => {
      const typed = Object.values(s.values)
        .filter((v) => v.value)
        .map((v) => ({ file: v.file, context: v.context, reason: 'contexts' as const }))
      const follow = (d: DroppedSecret) =>
        renamed && d.file === renamed.file && d.context === renamed.from ? { ...d, context: renamed.to } : d
      return { ...s, values: {}, dropped: addDropped(s.dropped, typed).map(follow) }
    })
    try {
      const fresh = await t.call('GetSettings')
      setStored(fresh)
      setSettings((s) => (s ? { ...s, clusters: fresh.clusters, hotbar: fresh.hotbar } : s))
      clusters.setState({ hotbar: fresh.hotbar })
      await clusters.getState().refresh()
      followContexts(fresh, renamed)
    } catch (e) {
      setError(toSparError(e).message)
    }
  }

  // Cluster IDs change with their contexts: unsaved prices follow their
  // context to its new ID, and go with one that is gone, rather than make an
  // orphan entry.
  const followContexts = (fresh: Settings, renamed?: { file: string; from: string; to: string }) => {
    const loaded = clusters.getState().clusters
    const follow = (edit: PriceEdit): PriceEdit | undefined => {
      // An entry with no loaded context is known by its ID alone.
      if (edit.name === undefined) return fresh.clusters[edit.id] ? edit : undefined
      const name = renamed && edit.file === renamed.file && edit.name === renamed.from ? renamed.to : edit.name
      const id = loaded.find((c) => c.file === edit.file && c.name === name)?.id
      return id === undefined ? undefined : { ...edit, id, name }
    }
    const moved = Object.values(priceEdits).map((edit) => ({ from: edit, to: follow(edit) }))
    setPriceEdits(Object.fromEntries(moved.flatMap(({ to }) => (to ? [[priceKey(to.id, to.file, to.name), to]] : []))))
    setPriced((id) => {
      // The context priced was listed under before the change.
      const was = infos.find((c) => c.id === id)
      const hit = moved.find(({ from }) =>
        was ? from.file === was.file && from.name === was.name : from.id === id,
      )
      if (hit) return hit.to?.id ?? ''
      return id === '' || loaded.some((c) => c.id === id) || fresh.clusters[id] ? id : ''
    })
  }

  const patch = (p: Partial<Settings>) => setSettings((s) => (s ? { ...s, ...p } : s))
  // id is the cluster's ID now; a new entry is bound to its context.
  const setTags = (id: string, p: Partial<ClusterTags>) =>
    setSettings((s) => {
      if (!s) return s
      const loaded = clusters.getState().clusters
      const tags = keyByContext(s.clusters, loaded)
      const c = loaded.find((x) => x.id === id)
      const binding = c && { file: c.file, context: c.name }
      return { ...s, clusters: { ...tags, [id]: { ...(tags[id] ?? { ...NO_TAGS, ...binding }), ...p } } }
    })
  const moveHotbar = (i: number, d: number) =>
    setSettings((s) => {
      if (!s) return s
      const h = [...s.hotbar]
      const j = i + d
      if (j < 0 || j >= h.length) return s
      ;[h[i], h[j]] = [h[j], h[i]]
      return { ...s, hotbar: h }
    })

  const save = async () => {
    if (!settings) return
    let costs = settings.costs
    const loaded = clusters.getState().clusters
    const tagged = keyByContext(settings.clusters, loaded)
    let editing = ''
    try {
      if (priceDraft) costs = costsOfDraft(priceDraft)
      for (const { id, file, name, draft } of Object.values(priceEdits)) {
        // The edit's context may have another ID, or none, by now.
        const key =
          name === undefined
            ? id
            : (loaded.find((c) => c.file === file && c.name === name)?.id ??
              Object.keys(tagged).find((k) => boundTo(tagged[k], file, name)) ??
              `unbound/price/${priceKey(id, file, name)}`)
        if (!draft && !tagged[key]?.costs) continue
        editing = `${name ?? id}: `
        // An empty block still replaces the default prices.
        const own = draft ? (costsOfDraft(draft) ?? {}) : undefined
        const binding = name === undefined ? undefined : { file, context: name }
        tagged[key] = { ...(tagged[key] ?? { ...NO_TAGS, ...binding }), costs: own }
      }
    } catch (e) {
      setError(editing + (e as Error).message)
      return
    }
    const next: Settings = {
      ...settings,
      costs,
      ai: settings.ai && fromForm(aiForm),
      kubeconfigSources: sourcesText
        .split('\n')
        .map((x) => x.trim())
        .filter(Boolean),
      clusters: Object.fromEntries(
        Object.entries(tagged).map(([id, tags]) => [id, { ...tags, metrics: cleanSource(tags.metrics) }]),
      ),
    }
    setSaving(true)
    setMoved(false)
    try {
      await t.call('SaveSettings', next)
    } catch (e) {
      // A declined confirmation keeps the edits and says nothing.
      setError(isCancelled(e) ? null : toSparError(e).message)
      setSaving(false)
      return
    }
    // An AI key is bound to the saved provider, so it is stored after it.
    let keyError: unknown
    try {
      for (const p of aiForm.providers) {
        if (!aiKeys[p.row]) continue
        await t.call('SetAIKey', p.name, aiKeys[p.row], keyOrigin(p))
        setAIKeys((k) => withoutKey(k, p.row))
      }
    } catch (e) {
      keyError = e
    }
    // What the backend holds now: it drops the key of a moved URL.
    const held = await t.call('GetSettings').catch(() => undefined)
    if (held) setAIForm((f) => withStored(f, held.ai))
    if (keyError !== undefined) {
      setError(`Settings saved, but the API key was not: ${toSparError(keyError).message}`)
      setSaving(false)
      return
    }
    // A secret is bound to the saved URL, so it is stored after it. The backend
    // refuses one whose ID no longer is what it was typed for.
    const typed = Object.entries(secrets.values).filter(([, s]) => s.value)
    const lost: DroppedSecret[] = []
    try {
      for (const [id, { value, ...expected }] of typed) {
        const { file, context } = expected
        if (!loaded.some((c) => c.id === id && c.file === file && c.name === context)) {
          lost.push({ file, context, reason: 'contexts' })
          continue
        }
        if (!needsSecret(next.clusters[id]?.metrics)) continue
        if (originOf(expected.origin) !== originOf(next.clusters[id]?.metrics?.url)) {
          lost.push({ file, context, reason: 'url' })
          continue
        }
        try {
          await t.call('SetMetricsSecret', id, value, expected)
        } catch (e) {
          const { code, message } = toSparError(e)
          if (code !== 'conflict') throw e
          const reason = message.startsWith('The URL changed') ? 'url' : 'contexts'
          lost.push({ file, context, reason })
        }
      }
    } catch (e) {
      setError(`Settings saved, but the metrics secret was not: ${toSparError(e).message}`)
      setSaving(false)
      return
    }
    const unsaved = addDropped(secrets.dropped, lost).length > 0
    setSecrets((s) => ({ values: {}, dropped: addDropped(s.dropped, lost), saved: unsaved }))
    // Saved: refreshing the views is best effort and must not read as a failed save.
    setError(null)
    // The save rewrote config.yaml: ask which load errors and warnings still
    // hold (bad prices do).
    const fresh = await t.call('GetSettings').catch(() => undefined)
    const notices = { configError: fresh?.configError, configWarnings: fresh?.configWarnings }
    setSettings((s) => (s ? { ...s, ...notices } : s))
    useAppSettings.getState().apply({ ...next, ...notices })
    clusters.setState({ hotbar: next.hotbar })
    await clusters.getState().refresh().catch(() => {})
    setFiles((await t.call('ListKubeconfigFiles').catch(() => [] as string[])) ?? [])
    // Entries the backend stored under other IDs than they were loaded or sent with.
    const rekeyed =
      !!fresh &&
      [stored?.clusters ?? {}, next.clusters].some((entries) =>
        Object.entries(entries).some(([id, t]) => {
          const now = fresh.clusters[id]
          return t.context !== undefined && !(now && boundTo(now, t.file, t.context))
        }),
      )
    if (unsaved || rekeyed) {
      setMoved(rekeyed)
      await refreshContexts()
      setSaving(false)
      return
    }
    setSaving(false)
    close(false)
  }

  const nameOf = (id: string) => infos.find((c) => c.id === id)?.name ?? id
  // By the IDs the list shows.
  const edited = keyByContext(settings?.clusters ?? {}, infos)
  // Loaded clusters, and any other entry with prices, so they can be fixed.
  const pricedClusters = [
    ...new Set([
      ...infos.map((c) => c.id),
      ...Object.entries(edited).flatMap(([id, tags]) => (tags.costs ? [id] : [])),
    ]),
  ].map((id) => ({ id, name: nameOf(id) }))
  const prices = priceDraft ?? draftOf(settings?.costs)
  const storedCosts = edited[priced]?.costs
  const pricedInfo = infos.find((c) => c.id === priced)
  const pricedContext = {
    file: pricedInfo?.file ?? edited[priced]?.file,
    name: pricedInfo?.name ?? edited[priced]?.context,
  }
  const editKey = priceKey(priced, pricedContext.file, pricedContext.name)
  const edit = priceEdits[editKey]
  const ownPrices = edit ? edit.draft : storedCosts ? draftOf(storedCosts) : null
  const editOwnPrices = (draft: PriceDraft | null) =>
    setPriceEdits((e) => ({ ...e, [editKey]: { id: priced, ...pricedContext, draft } }))

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="flex max-h-[85vh] flex-col sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>Settings</DialogTitle>
          <DialogDescription className="break-all">
            Saved to {settings?.configPath ?? 'config.yaml'} and applied without a restart.
          </DialogDescription>
        </DialogHeader>
        {!settings ? (
          <p className="text-xs text-muted-foreground">{error ?? 'Loading settings…'}</p>
        ) : (
          <Tabs
            defaultValue={initialTab ?? (initialFile ? 'files' : 'general')}
            className="min-h-0 flex-1 [&>[data-slot=tabs-content]]:min-h-0 [&>[data-slot=tabs-content]]:overflow-auto"
          >
            <TabsList>
              <TabsTrigger value="general">General</TabsTrigger>
              <TabsTrigger value="sources">Kubeconfig sources</TabsTrigger>
              <TabsTrigger value="clusters">Clusters</TabsTrigger>
              <TabsTrigger value="metrics">Metrics</TabsTrigger>
              <TabsTrigger value="hotbar">Hotbar</TabsTrigger>
              <TabsTrigger value="prices">Prices</TabsTrigger>
              <TabsTrigger value="ai">AI</TabsTrigger>
              <TabsTrigger value="files">Kubeconfig files</TabsTrigger>
            </TabsList>

            <TabsContent value="general">
              <Section>
                {settings.configError && <ConfigErrorNotice message={settings.configError} className="rounded border" />}
                {!!settings.configWarnings?.length && (
                  <div className="grid gap-1 rounded border bg-status-warn/10 p-2">
                    <span className="font-medium">config.yaml warnings</span>
                    <ul aria-label="config.yaml warnings" className="list-disc pl-4">
                      {settings.configWarnings.map((w, i) => (
                        <li key={i} className="break-all">
                          {w}
                        </li>
                      ))}
                    </ul>
                  </div>
                )}
                <fieldset className="grid gap-1">
                  <legend className="mb-1 font-medium">Theme</legend>
                  <div className="flex gap-3">
                    {THEMES.map((x) => (
                      <label key={x} className="inline-flex items-center gap-1">
                        <input
                          type="radio"
                          name="theme"
                          checked={theme === x}
                          onChange={() => useTheme.getState().setTheme(x)}
                        />
                        {x[0].toUpperCase() + x.slice(1)}
                      </label>
                    ))}
                  </div>
                </fieldset>
                <div className="grid gap-1">
                  <span className="font-medium">Text size</span>
                  <div className="flex items-center gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      aria-label="Decrease text size"
                      disabled={fontScale <= FONT_SCALE_MIN}
                      onClick={() => useTheme.getState().zoom(-1)}
                    >
                      A−
                    </Button>
                    <span aria-live="polite" className="w-12 text-center tabular-nums">
                      {Math.round(fontScale * 100)}%
                    </span>
                    <Button
                      variant="outline"
                      size="sm"
                      aria-label="Increase text size"
                      disabled={fontScale >= FONT_SCALE_MAX}
                      onClick={() => useTheme.getState().zoom(1)}
                    >
                      A+
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={fontScale === 1}
                      onClick={() => useTheme.getState().zoom(0)}
                    >
                      Reset
                    </Button>
                  </div>
                  <span className="text-muted-foreground">Also ⌘= / ⌘- / ⌘0. Applies at once.</span>
                </div>
                <fieldset className="grid gap-1">
                  <legend className="mb-1 font-medium">Cluster list</legend>
                  <label className="flex items-center gap-2">
                    Sort by
                    <select
                      aria-label="Sort clusters"
                      value={listSort}
                      onChange={(e) => useClusterListPrefs.getState().setSort(e.target.value as ClusterSort)}
                      className="rounded border bg-background px-1 py-0.5"
                    >
                      <option value="source">Kubeconfig order</option>
                      <option value="name">Name</option>
                    </select>
                  </label>
                  <label className="inline-flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={hideUnreachable}
                      onChange={(e) => useClusterListPrefs.getState().setHideUnreachable(e.target.checked)}
                    />
                    Hide unreachable clusters
                  </label>
                  <span className="text-muted-foreground">Applies at once to the catalog and the cluster picker.</span>
                </fieldset>
                <NumberField
                  label="Informer grace (seconds)"
                  hint="How long an unused informer keeps running (10–3600)."
                  value={settings.informerGraceSeconds}
                  onChange={(v) => patch({ informerGraceSeconds: v })}
                />
                <NumberField
                  label="Log buffer (lines)"
                  hint="Lines each log tab keeps (1,000–1,000,000). Applies to tabs opened afterwards."
                  value={settings.logBufferLines}
                  onChange={(v) => patch({ logBufferLines: v })}
                />
                <NumberField
                  label="Metrics poll (seconds)"
                  hint="How often the Pods and Nodes tables, pod and node details and storage views read usage (5–600)."
                  value={settings.metricsPollSeconds}
                  onChange={(v) => patch({ metricsPollSeconds: v })}
                />
                <TextField
                  label="Debug container image"
                  hint="Used by Debug on a pod. Empty means busybox."
                  value={settings.debugImage ?? ''}
                  onChange={(v) => patch({ debugImage: v })}
                />
                <TextField
                  label="Node shell image"
                  hint="Runs privileged on the node; changing it asks for confirmation. Empty means busybox."
                  value={settings.nodeShellImage ?? ''}
                  onChange={(v) => patch({ nodeShellImage: v })}
                />
                <UpdateSettings />
                <DiagnosticsSettings onError={setError} />
              </Section>
            </TabsContent>

            <TabsContent value="sources">
              <Section>
                <label className="grid gap-1">
                  <span className="font-medium">Kubeconfig sources</span>
                  <textarea
                    aria-label="Kubeconfig sources"
                    rows={6}
                    className="rounded border bg-background p-2 font-mono"
                    placeholder={settings.defaultSources.join('\n')}
                    value={sourcesText}
                    onChange={(e) => setSourcesText(e.target.value)}
                  />
                </label>
                <p className="text-muted-foreground">
                  One absolute file or folder per line (~/ is expanded). Leave empty to use the defaults:{' '}
                  <span className="font-mono">{settings.defaultSources.join(', ') || 'none'}</span>.
                </p>
                <label className="flex items-start gap-2">
                  <input
                    type="checkbox"
                    checked={settings.cloudKubeconfigs}
                    onChange={(e) => patch({ cloudKubeconfigs: e.target.checked })}
                  />
                  <span>
                    Also include clusters added from cloud accounts (
                    <span className="font-mono break-all">{settings.cloudKubeconfigDir}</span>)
                  </span>
                </label>
              </Section>
            </TabsContent>

            <TabsContent value="clusters">
              <Section>
                {infos.length === 0 && <p className="text-muted-foreground">No clusters.</p>}
                <ul className="grid gap-1">
                  {infos.map((c) => {
                    const tags = { ...NO_TAGS, ...edited[c.id] }
                    return (
                      <li key={c.id} className="flex items-center gap-3">
                        <span className="min-w-0 flex-1 truncate" title={c.id}>
                          {c.name}
                        </span>
                        <label className="inline-flex items-center gap-1">
                          <input
                            type="checkbox"
                            aria-label={`${c.name} production`}
                            checked={tags.production}
                            onChange={(e) => setTags(c.id, { production: e.target.checked })}
                          />
                          Production
                        </label>
                        <label className="inline-flex items-center gap-1">
                          <input
                            type="checkbox"
                            aria-label={`${c.name} read-only`}
                            checked={tags.readOnly}
                            onChange={(e) => setTags(c.id, { readOnly: e.target.checked })}
                          />
                          Read-only
                        </label>
                        <label className="inline-flex items-center gap-1" title="Allow privileged node shells on this cluster">
                          <input
                            type="checkbox"
                            aria-label={`${c.name} node shell`}
                            checked={!!tags.nodeShell}
                            onChange={(e) => setTags(c.id, { nodeShell: e.target.checked })}
                          />
                          Node shell
                        </label>
                        <select
                          aria-label={`${c.name} AI policy`}
                          title="What AI may send from this cluster. Unset: off on production, any otherwise."
                          className="rounded border bg-background px-1 py-0.5"
                          value={tags.aiPolicy ?? (tags.production ? 'off' : 'any')}
                          onChange={(e) => {
                            const policy = e.target.value as AIPolicy
                            // Unset already means any there, and turns off with a Production tag.
                            setTags(c.id, { aiPolicy: policy === 'any' && !tags.production ? undefined : policy })
                          }}
                        >
                          <option value="off">AI off</option>
                          <option value="local-only">AI local only</option>
                          <option value="any">AI any provider</option>
                        </select>
                        <input
                          aria-label={`${c.name} colour`}
                          className="w-28 rounded border bg-background px-1 py-0.5"
                          placeholder="auto"
                          value={tags.color ?? ''}
                          onChange={(e) => setTags(c.id, { color: e.target.value || undefined })}
                        />
                      </li>
                    )
                  })}
                </ul>
              </Section>
            </TabsContent>

            <TabsContent value="metrics">
              <Section>
                <MetricsSettings
                  saved={keyByContext(stored?.clusters ?? {}, infos)}
                  edited={edited}
                  saving={saving}
                  secrets={Object.fromEntries(Object.entries(secrets.values).map(([id, s]) => [id, s.value]))}
                  onChange={(id, metrics) => setTags(id, { metrics })}
                  onSecret={(id, v) => {
                    const cluster = infos.find((c) => c.id === id)
                    if (!cluster) return
                    const src = edited[id]?.metrics
                    setSecrets((s) => {
                      const typed = typedSecret(s.values[id], v, cluster, src)
                      const again = { file: cluster.file, context: cluster.name }
                      return {
                        ...s,
                        values: { ...s.values, [id]: typed },
                        dropped: v ? s.dropped.filter((d) => !sameContext(d, again)) : s.dropped,
                      }
                    })
                  }}
                />
              </Section>
            </TabsContent>

            <TabsContent value="hotbar">
              <Section>
                {settings.hotbar.length === 0 && (
                  <p className="text-muted-foreground">Nothing pinned. Pin clusters from the catalog.</p>
                )}
                <ol className="grid gap-1">
                  {settings.hotbar.map((id, i) => (
                    <li key={id} className="flex items-center gap-1">
                      <span className="w-5 text-muted-foreground">{i + 1}</span>
                      <span className="min-w-0 flex-1 truncate">{nameOf(id)}</span>
                      <Button
                        size="icon-xs"
                        variant="ghost"
                        aria-label={`Move ${nameOf(id)} up`}
                        disabled={i === 0}
                        onClick={() => moveHotbar(i, -1)}
                      >
                        <ArrowUp />
                      </Button>
                      <Button
                        size="icon-xs"
                        variant="ghost"
                        aria-label={`Move ${nameOf(id)} down`}
                        disabled={i === settings.hotbar.length - 1}
                        onClick={() => moveHotbar(i, 1)}
                      >
                        <ArrowDown />
                      </Button>
                      <Button
                        size="icon-xs"
                        variant="ghost"
                        aria-label={`Unpin ${nameOf(id)}`}
                        onClick={() => patch({ hotbar: settings.hotbar.filter((x) => x !== id) })}
                      >
                        <X />
                      </Button>
                    </li>
                  ))}
                </ol>
              </Section>
            </TabsContent>

            <TabsContent value="prices">
              <Section>
                <ClusterPriceSettings
                  clusters={pricedClusters}
                  selected={priced}
                  onSelect={setPriced}
                  defaults={prices}
                  onDefaults={setPriceDraft}
                  own={ownPrices}
                  onOwn={editOwnPrices}
                />
              </Section>
            </TabsContent>

            <TabsContent value="ai">
              <Section>
                <AITab
                  value={aiForm}
                  keys={aiKeys}
                  busy={saving || aiBusy}
                  onBusy={setAIBusy}
                  onChange={(ai) => {
                    setAIForm(ai)
                    // Save sends the block only when there is one to edit.
                    setSettings((s) => s && { ...s, ai: s.ai ?? { providers: [] } })
                  }}
                  onKeys={setAIKeys}
                  onStored={(ai) => setAIForm((f) => withStored(f, ai))}
                />
              </Section>
            </TabsContent>

            {/* Kept mounted while another tab shows, so unsaved edits survive. */}
            <TabsContent value="files" forceMount className="flex min-h-0 gap-3 data-[state=inactive]:hidden">
              <ul
                aria-label="Kubeconfig files"
                className="grid w-56 shrink-0 content-start gap-0.5 overflow-auto text-xs"
              >
                {files.length === 0 && <li className="text-muted-foreground">No kubeconfig files found.</li>}
                {files.map((f) => (
                  <li key={f}>
                    <button
                      type="button"
                      className="w-full truncate rounded px-1 py-0.5 text-left font-mono hover:bg-accent aria-[current=true]:bg-accent"
                      aria-current={f === file}
                      title={f}
                      onClick={() => f !== file && guard(() => setFile(f))}
                    >
                      {f}
                    </button>
                  </li>
                ))}
              </ul>
              {file ? (
                <KubeconfigEditor
                  key={file}
                  path={file}
                  onDirtyChange={setFileDirty}
                  onChanged={(renamed) => void refreshContexts(renamed && { file, ...renamed })}
                />
              ) : (
                <p className="text-xs text-muted-foreground">
                  Pick a file to edit. Saves are validated and keep a timestamped .bak.&lt;time&gt; copy.
                </p>
              )}
            </TabsContent>
          </Tabs>
        )}
        {secrets.dropped.length > 0 && (
          <ul role="alert" className="grid gap-1 text-xs text-status-error">
            {secrets.dropped.map((d) => (
              <li key={`${d.file}\n${d.context}`} className="flex items-center gap-2">
                <span className="min-w-0 break-all">
                  {secrets.saved && 'Settings saved. '}
                  {DROP_REASONS[d.reason]} ({d.context} in {d.file})
                </span>
                <Button
                  variant="ghost"
                  size="xs"
                  className="ml-auto"
                  aria-label={`Dismiss ${d.context}`}
                  onClick={() => setSecrets((s) => ({ ...s, dropped: s.dropped.filter((x) => !sameContext(x, d)) }))}
                >
                  Dismiss
                </Button>
              </li>
            ))}
          </ul>
        )}
        {moved && (
          <p role="status" className="text-xs text-status-warn">
            Clusters changed while Settings was open; settings were kept with their contexts.
          </p>
        )}
        {settings && error && (
          <p role="alert" className="text-xs text-status-error">
            {error}
          </p>
        )}
        {pending && (
          <div role="alert" className="flex items-center gap-2 rounded border border-status-warn/50 p-2 text-xs">
            <span>The kubeconfig file has unsaved changes.</span>
            <Button size="xs" variant="outline" className="ml-auto" onClick={() => setPending(null)}>
              Keep editing
            </Button>
            <Button
              size="xs"
              variant="destructive"
              onClick={() => {
                const action = pending
                setPending(null)
                setFileDirty(false)
                action()
              }}
            >
              Discard changes
            </Button>
          </div>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={() => close(false)}>
            Cancel
          </Button>
          <Button disabled={!settings || saving || aiBusy} onClick={() => void save()}>
            Save
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
