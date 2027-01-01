import { useEffect, useRef, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { isUsable } from '@/features/clusters/clusterStore'
import { toSparError } from '@/transport/transport'
import type { ClusterTags, MetricsSource, MetricsSourceStatus } from '@/transport/types'
import { cleanSource, needsSecret, unknownMode } from './metricsSource'

const MODES = [
  ['auto', 'Auto-detect'],
  ['service', 'Service'],
  ['url', 'Direct URL'],
  ['off', 'Off'],
] as const

function Field({
  label,
  value,
  onChange,
  placeholder,
}: {
  label: string
  value: string | undefined
  onChange(v: string): void
  placeholder?: string
}) {
  return (
    <label className="flex items-center gap-2">
      <span className="w-28 shrink-0 font-medium">{label}</span>
      <input
        className="w-80 rounded border bg-background px-2 py-1 font-mono"
        value={value ?? ''}
        placeholder={placeholder}
        onChange={(e) => onChange(e.target.value.trim())}
      />
    </label>
  )
}

/** describe is the status line of a resolved source. */
function describe(s: MetricsSourceStatus, probed: boolean): string {
  if (s.mode === 'none') return s.problem ?? 'No source'
  const where = `${s.endpoint} (${s.origin})`
  if (s.problem) return `${where}: ${s.problem}`
  return probed ? `Connected: ${where}` : `${where}: not tested`
}

/**
 * MetricsSettings edits one cluster's Prometheus or Mimir source (ADR 0010).
 * The password or token is write-only: it is sent with Test, or stored by the
 * dialog's Save, and never read back.
 */
export function MetricsSettings({
  saved,
  edited,
  secrets,
  saving,
  onChange,
  onSecret,
}: {
  /** The cluster settings as stored, and as being edited. */
  saved: Record<string, ClusterTags>
  edited: Record<string, ClusterTags>
  secrets: Record<string, string>
  /** Save clears what was typed, so nothing is typed while it runs. */
  saving: boolean
  onChange(id: string, src: MetricsSource): void
  onSecret(id: string, secret: string): void
}) {
  const t = useTransport()
  const clusters = useClusterStore()
  const infos = useStore(clusters, (s) => s.clusters)
  const [picked, setPicked] = useState<string | null>(null)
  const id = picked ?? infos[0]?.id
  const usable = useStore(clusters, (s) => isUsable(s, id))
  const storedMode = id ? saved[id]?.metrics?.mode : undefined
  // A direct URL, or off, is described without contacting anything.
  const ask = !!id && (usable || storedMode === 'url' || storedMode === 'off')
  // result belongs to the cluster named by its id; others' are not shown.
  // probed: the source was contacted, not only described.
  const [result, setResult] = useState<{ id: string; status?: MetricsSourceStatus; probed?: boolean; error?: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const [removed, setRemoved] = useState(0)
  // Counts edits and tests: a reply to a request made before one is stale.
  const generation = useRef(0)

  useEffect(() => {
    if (!ask || !id) return
    let cancelled = false
    const asked = generation.current
    const current = () => !cancelled && generation.current === asked
    t.call('MetricsSource', id).then(
      (status) => current() && setResult({ id, status, probed: usable }),
      (e: unknown) => current() && setResult({ id, error: toSparError(e).message }),
    )
    return () => {
      cancelled = true
    }
  }, [ask, usable, id, removed, t])

  if (!id) return <p className="text-muted-foreground">No clusters.</p>

  const src = edited[id]?.metrics ?? {}
  const mode = src.mode || 'auto'
  // What is shown describes the source as it was, not as edited.
  const forget = () => {
    generation.current++
    setResult(null)
  }
  const patch = (p: MetricsSource) => {
    forget()
    onChange(id, { ...src, ...p })
  }
  const unknown = unknownMode(src)
  const shown = result?.id === id ? result : null
  const status = shown?.status
  const secretLabel = src.auth === 'basic' ? 'Password' : 'Token'
  // Only a direct URL is tested without the cluster.
  const testable = usable || mode === 'url' || mode === 'off'

  const test = async () => {
    setBusy(true)
    const asked = ++generation.current
    const show = (r: { status?: MetricsSourceStatus; probed?: boolean; error?: string }) => {
      if (generation.current === asked) setResult({ id, ...r })
    }
    try {
      const secret = needsSecret(src) ? (secrets[id] ?? '') : ''
      show({ probed: true, status: await t.call('TestMetricsSource', id, cleanSource(src) ?? {}, secret) })
    } catch (e) {
      show({ error: toSparError(e).message })
    }
    setBusy(false)
  }

  const removeSecret = async () => {
    try {
      const cluster = infos.find((c) => c.id === id)
      await t.call('SetMetricsSecret', id, '', {
        file: cluster?.file ?? '',
        context: cluster?.name ?? '',
        origin: saved[id]?.metrics?.url ?? '',
      })
      onSecret(id, '')
      setRemoved((n) => n + 1)
    } catch (e) {
      setResult({ id, error: toSparError(e).message })
    }
  }

  return (
    <>
      <label className="flex items-center gap-2">
        <span className="w-28 shrink-0 font-medium">Cluster</span>
        <select
          aria-label="Metrics cluster"
          className="w-80 rounded border bg-background px-1 py-1"
          value={id}
          onChange={(e) => setPicked(e.target.value)}
        >
          {infos.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
      </label>
      <fieldset className="flex gap-3">
        <legend className="mb-1 font-medium">Source</legend>
        {MODES.map(([value, label]) => (
          <label key={value} className="inline-flex items-center gap-1">
            <input type="radio" name="metrics-mode" checked={mode === value} onChange={() => patch({ mode: value })} />
            {label}
          </label>
        ))}
      </fieldset>
      {unknown && (
        <p role="alert" className="text-status-error">
          Unknown source mode “{unknown}” in config.yaml. It is kept until you choose one above.
        </p>
      )}
      {mode === 'service' && (
        <>
          <Field label="Namespace" value={src.namespace} onChange={(namespace) => patch({ namespace })} />
          <Field label="Service" value={src.service} onChange={(service) => patch({ service })} />
          <Field label="Port" value={src.port} placeholder="name or number" onChange={(port) => patch({ port })} />
          <label className="flex items-center gap-2">
            <span className="w-28 shrink-0 font-medium">Scheme</span>
            <select
              aria-label="Scheme"
              className="rounded border bg-background px-1 py-1"
              value={src.scheme || 'http'}
              onChange={(e) => patch({ scheme: e.target.value })}
            >
              <option value="http">http</option>
              <option value="https">https</option>
            </select>
          </label>
          <Field label="Path prefix" value={src.pathPrefix} onChange={(pathPrefix) => patch({ pathPrefix })} />
        </>
      )}
      {mode === 'url' && (
        <>
          <Field label="URL" value={src.url} placeholder="https://…" onChange={(url) => patch({ url })} />
          <Field label="CA file" value={src.caFile} placeholder="~/… (optional)" onChange={(caFile) => patch({ caFile })} />
          <label className="flex items-center gap-2">
            <span className="w-28 shrink-0 font-medium">Authentication</span>
            <select
              aria-label="Authentication"
              className="rounded border bg-background px-1 py-1"
              value={src.auth || 'none'}
              onChange={(e) => patch({ auth: e.target.value as MetricsSource['auth'] })}
            >
              <option value="none">None</option>
              <option value="basic">Basic</option>
              <option value="bearer">Bearer token</option>
            </select>
          </label>
          {src.auth === 'basic' && (
            <Field label="Username" value={src.username} onChange={(username) => patch({ username })} />
          )}
          {needsSecret(src) && (
            <div className="flex items-center gap-2">
              <label className="flex items-center gap-2">
                <span className="w-28 shrink-0 font-medium">{secretLabel}</span>
                <input
                  type="password"
                  autoComplete="new-password"
                  className="w-80 rounded border bg-background px-2 py-1 disabled:opacity-50"
                  disabled={saving}
                  value={secrets[id] ?? ''}
                  onChange={(e) => {
                    forget()
                    onSecret(id, e.target.value)
                  }}
                />
              </label>
              {status && <span className="text-muted-foreground">{status.secretSet ? 'Saved' : 'Not set'}</span>}
              {status?.secretSet && (
                <Button variant="ghost" size="xs" onClick={() => void removeSecret()}>
                  Remove saved {secretLabel.toLowerCase()}
                </Button>
              )}
            </div>
          )}
          {needsSecret(src) && (
            <p className="text-muted-foreground">
              Kept in the macOS Keychain for this URL’s host, never in config.yaml. Save stores it.
            </p>
          )}
        </>
      )}
      {mode !== 'off' && (
        <Field label="Tenant" value={src.tenant} placeholder="X-Scope-OrgID (optional)" onChange={(tenant) => patch({ tenant })} />
      )}
      <div className="flex items-center gap-2">
        <Button variant="outline" size="sm" disabled={busy || !testable} onClick={() => void test()}>
          Test
        </Button>
        <p role="status" className={shown?.error || status?.problem ? 'text-status-error' : ''}>
          {shown?.error ?? (status ? describe(status, !!shown?.probed) : usable ? '' : 'Connect the cluster to see or test its source.')}
        </p>
      </div>
      {status?.candidates?.map((c) => (
        <Button
          key={c}
          variant="outline"
          size="xs"
          className="justify-self-start"
          onClick={() => {
            // "namespace/service:port"
            const [namespace, rest] = c.split('/')
            const [service, port] = rest.split(':')
            patch({ mode: 'service', namespace, service, port })
          }}
        >
          Use {c}
        </Button>
      ))}
    </>
  )
}
