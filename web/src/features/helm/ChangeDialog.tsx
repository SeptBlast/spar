import { useEffect, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useDockStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { errorText } from '@/features/actions/actionText'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { TypedConfirm } from '@/features/actions/TypedConfirm'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { isUsable } from '@/features/clusters/clusterStore'
import { shortName } from '@/features/clusters/health'
import { useEditorTheme } from '@/features/editor/theme'
import { Editor } from '@/lib/monaco'
import { toSparError } from '@/transport/transport'
import type { HelmPlan, HelmUpgradeRequest } from '@/transport/types'
import type { ReleaseKey } from './helmStore'
import { ObjectChanges } from './ObjectChanges'

/** What the dialog starts from. */
export type ChangeStart =
  | { mode: 'upgrade'; release: ReleaseKey }
  | { mode: 'install'; cluster: string; chart: string; version: string; values: string }

interface Form {
  cluster: string
  namespace: string
  release: string
  chart: string
  version: string
  values: string
  wait: boolean
  rollbackOnFailure: boolean
  /** Install: create the namespace. */
  createNamespace: boolean
  /** Upgrade: merge the values over the current ones. */
  reuseValues: boolean
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <label className="grid gap-1 text-xs">
      <span>{label}</span>
      {children}
    </label>
  )
}

function Check({ label, checked, onChange }: { label: string; checked: boolean; onChange(v: boolean): void }) {
  return (
    <label className="flex items-center gap-2 text-xs">
      <input type="checkbox" className="size-3.5 accent-primary" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      {label}
    </label>
  )
}

/**
 * ChangeDialog installs or upgrades a release: a values editor, then a
 * preview of the rendered objects, then apply. Apply is only offered for the
 * preview of exactly what is in the form, with the previewed chart version.
 * A production cluster asks for the release name when the preview deletes
 * something or scales a workload to zero.
 */
export function ChangeDialog({ start, onClose }: { start: ChangeStart; onClose(): void }) {
  const transport = useTransport()
  const dock = useDockStore()
  const clusters = useClusterStore()
  const theme = useEditorTheme()
  const upgrade = start.mode === 'upgrade'
  const usable = useStore(clusters, (s) => s.clusters.filter((c) => isUsable(s, c.id)).map((c) => c.id).join('\n'))
  const [form, setForm] = useState<Form>(() => ({
    cluster: upgrade ? start.release.cluster : start.cluster,
    namespace: upgrade ? start.release.namespace : 'default',
    release: upgrade ? start.release.name : '',
    chart: upgrade ? '' : start.chart,
    version: upgrade ? '' : start.version,
    values: upgrade ? '' : start.values,
    wait: false,
    rollbackOnFailure: false,
    createNamespace: false,
    reuseValues: false,
  }))
  const set = <K extends keyof Form>(k: K, v: Form[K]) => setForm((f) => ({ ...f, [k]: v }))
  const { readOnly, production } = useClusterGuards(form.cluster)
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [previewing, setPreviewing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [preview, setPreview] = useState<{ key: string; plan: HelmPlan } | null>(null)
  // An upgrade starts from the release's values and, when one cached chart
  // has its chart's name, from that chart.
  const [loaded, setLoaded] = useState(!upgrade)
  const [suggestions, setSuggestions] = useState<string[]>([])

  const target = upgrade ? start.release : null
  useEffect(() => {
    if (!target) return
    let live = true
    void (async () => {
      try {
        const current = await transport.call('HelmRelease', target.cluster, target.namespace, target.name, 0)
        const found = (await transport.call('HelmSearchCharts', current.chart)) ?? []
        const refs = found.filter((c) => c.name === current.chart).map((c) => `${c.repo}/${c.name}`)
        if (!live) return
        setSuggestions(refs)
        setForm((f) => ({ ...f, values: current.values, chart: refs.length === 1 ? refs[0] : f.chart }))
        setLoaded(true)
      } catch (e) {
        if (live) setError(errorText(e))
      }
    })()
    return () => {
      live = false
    }
  }, [transport, target])

  const request = (version: string, confirm: string, previewed?: HelmPlan): HelmUpgradeRequest & { createNamespace: boolean } => ({
    cluster: form.cluster,
    namespace: form.namespace.trim(),
    release: form.release.trim(),
    chart: form.chart.trim(),
    version,
    values: form.values,
    wait: form.wait,
    timeoutSeconds: 0,
    rollbackOnFailure: form.rollbackOnFailure,
    createNamespace: form.createNamespace,
    reuseValues: form.reuseValues,
    resetValues: !form.reuseValues,
    confirm,
    chartDigest: previewed?.chartDigest ?? '',
    revision: previewed?.revision ?? 0,
    revisionDeployed: previewed?.revisionDeployed ?? '',
  })
  const key = JSON.stringify(request(form.version.trim(), ''))
  const plan = preview?.key === key ? preview.plan : null
  const complete = loaded && !!form.cluster && !!form.namespace.trim() && !!form.release.trim() && !!form.chart.trim()
  const needsName = production && (plan?.risks?.length ?? 0) > 0

  const call = (version: string, confirm: string, previewed?: HelmPlan) => {
    const { createNamespace, reuseValues, resetValues, ...common } = request(version, confirm, previewed)
    return {
      upgrade: { ...common, reuseValues, resetValues },
      install: { ...common, createNamespace },
    }
  }

  const runPreview = async () => {
    setPreviewing(true)
    setError(null)
    setPreview(null)
    try {
      const req = call(form.version.trim(), '')
      const p = upgrade
        ? await transport.call('HelmUpgradePreview', req.upgrade)
        : await transport.call('HelmInstallPreview', req.install)
      setPreview({ key, plan: p })
    } catch (e) {
      setError(errorText(e))
    } finally {
      setPreviewing(false)
    }
  }

  const apply = async () => {
    if (!plan) return
    setBusy(true)
    setError(null)
    try {
      const req = call(plan.version, needsName ? typed : '', plan)
      const id = upgrade ? await transport.call('HelmUpgrade', req.upgrade) : await transport.call('HelmInstall', req.install)
      const release = { cluster: form.cluster, namespace: form.namespace.trim(), name: form.release.trim() }
      dock.getState().openHelm(release, id, `${upgrade ? 'upgrade' : 'install'} ${release.name}`)
      onClose()
    } catch (e) {
      setBusy(false)
      setError(errorText(e))
      // The chart or the release moved on: preview again.
      if (toSparError(e).code === 'conflict') setPreview(null)
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-4xl">
        <DialogHeader>
          <DialogTitle>{upgrade ? `Upgrade ${start.release.name}` : 'Install chart'}</DialogTitle>
          <DialogDescription>
            {upgrade ? `${start.release.namespace}/${start.release.name}` : 'A new release.'} Preview the rendered objects
            before applying.
          </DialogDescription>
        </DialogHeader>
        <div className="grid grid-cols-2 gap-2">
          {!upgrade && (
            <>
              <Field label="Cluster">
                <select
                  className="h-9 rounded-md border border-input bg-transparent px-2 text-sm"
                  value={form.cluster}
                  onChange={(e) => set('cluster', e.target.value)}
                >
                  <option value="">Choose a connected cluster</option>
                  {usable
                    .split('\n')
                    .filter(Boolean)
                    .map((id) => (
                      <option key={id} value={id}>
                        {shortName(id)}
                      </option>
                    ))}
                </select>
              </Field>
              <Field label="Namespace">
                <Input value={form.namespace} onChange={(e) => set('namespace', e.target.value)} />
              </Field>
              <Field label="Release name">
                <Input value={form.release} onChange={(e) => set('release', e.target.value)} />
              </Field>
            </>
          )}
          <Field label="Chart (repo/name or oci://…)">
            <Input list="helm-chart-refs" value={form.chart} onChange={(e) => set('chart', e.target.value)} />
          </Field>
          <Field label="Version">
            <Input placeholder="latest" value={form.version} onChange={(e) => set('version', e.target.value)} />
          </Field>
        </div>
        <datalist id="helm-chart-refs">
          {suggestions.map((s) => (
            <option key={s} value={s} />
          ))}
        </datalist>
        <div className="flex flex-wrap gap-x-4 gap-y-1">
          <Check label="Wait until resources are ready" checked={form.wait} onChange={(v) => set('wait', v)} />
          <Check label="Roll back on failure" checked={form.rollbackOnFailure} onChange={(v) => set('rollbackOnFailure', v)} />
          {upgrade ? (
            <Check label="Merge over the current values" checked={form.reuseValues} onChange={(v) => set('reuseValues', v)} />
          ) : (
            <Check label="Create the namespace" checked={form.createNamespace} onChange={(v) => set('createNamespace', v)} />
          )}
        </div>
        <div role="group" aria-label="Values" className="h-56 overflow-hidden rounded border">
          {loaded ? (
            <Editor
              value={form.values}
              language="yaml"
              theme={theme}
              onChange={(v) => set('values', v ?? '')}
              options={{ automaticLayout: true, minimap: { enabled: false }, scrollBeyondLastLine: false, fontSize: 12, tabSize: 2 }}
            />
          ) : (
            !error && <p className="p-3 text-xs text-muted-foreground">Loading values…</p>
          )}
        </div>
        {plan && (
          <section aria-label="Preview" className="grid gap-2">
            <h3 className="text-sm font-semibold">
              {plan.chart} {plan.chartVersion}
            </h3>
            {(plan.risks ?? []).map((r) => (
              <p key={r} className="text-xs text-status-error">
                {r}
              </p>
            ))}
            <ObjectChanges changes={plan.changes ?? []} />
            {!!plan.hooks?.length && (
              <div className="text-xs">
                <h4 className="font-semibold">Hooks</h4>
                <ul aria-label="Hooks">
                  {plan.hooks.map((h) => (
                    <li key={`${h.kind}/${h.name}`} className="font-mono">
                      {h.kind} {h.name} ({(h.events ?? []).join(', ')})
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {!!plan.crds?.length && (
              <div className="text-xs">
                <h4 className="font-semibold">Custom resource definitions, created if missing</h4>
                <ul aria-label="Custom resource definitions">
                  {plan.crds.map((name) => (
                    <li key={name} className="font-mono">
                      {name}
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </section>
        )}
        {needsName && <TypedConfirm phrase={form.release.trim()} value={typed} onChange={setTyped} />}
        {error && (
          <p role="alert" className="text-sm break-words whitespace-pre-line text-status-error">
            {error}
          </p>
        )}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <Button variant="outline" disabled={!complete || previewing || busy} onClick={() => void runPreview()}>
            {previewing ? 'Rendering…' : 'Preview'}
          </Button>
          <GuardedButton
            readOnly={readOnly}
            disabled={!plan || busy || (needsName && typed !== form.release.trim())}
            onClick={() => void apply()}
          >
            {upgrade ? 'Upgrade' : 'Install'}
          </GuardedButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
