import { useEffect, useState, type ReactNode } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { formatAge, useNow } from '@/lib/age'
import { cn } from '@/lib/utils'
import type { ObjectRef, ResourceType } from '@/transport/types'
import { record, str, stringMap, visibleAnnotations } from './fields'
import { Tree } from './overviews/kit'
import type { OverviewProps } from './overviews/registry'

interface OwnerReference {
  apiVersion: string
  kind: string
  name: string
  uid?: string
  controller?: boolean
}

interface Condition {
  type: string
  status: string
  reason?: string
  message?: string
  lastTransitionTime?: string
}

function conditionsOf(obj: Record<string, unknown>): Condition[] {
  const list = record(obj.status).conditions
  if (!Array.isArray(list)) return []
  return list.map((c) => {
    const r = record(c)
    return {
      type: str(r.type),
      status: str(r.status),
      reason: str(r.reason),
      message: str(r.message),
      lastTransitionTime: str(r.lastTransitionTime),
    }
  })
}

function ownersOf(meta: Record<string, unknown>): OwnerReference[] {
  const list = meta.ownerReferences
  if (!Array.isArray(list)) return []
  return list.map((o) => {
    const r = record(o)
    return { apiVersion: str(r.apiVersion), kind: str(r.kind), name: str(r.name), uid: str(r.uid), controller: r.controller === true }
  })
}

function splitAPIVersion(apiVersion: string): { group: string; version: string } {
  const i = apiVersion.indexOf('/')
  return i < 0 ? { group: '', version: apiVersion } : { group: apiVersion.slice(0, i), version: apiVersion.slice(i + 1) }
}

/** useResourceTypes lists a cluster's resource types when `enabled`. */
function useResourceTypes(cluster: string, enabled: boolean): ResourceType[] | null {
  const transport = useTransport()
  const [types, setTypes] = useState<{ cluster: string; list: ResourceType[] } | null>(null)
  const usable = useClusterUsable(cluster)
  useEffect(() => {
    if (!enabled || !usable) return
    let live = true
    transport.call('ListResourceTypes', cluster).then(
      (list) => live && setTypes({ cluster, list: list ?? [] }),
      () => live && setTypes({ cluster, list: [] }),
    )
    return () => {
      live = false
    }
  }, [transport, cluster, enabled, usable])
  return types?.cluster === cluster ? types.list : null
}

/**
 * Overview of one object (spec §6.4): metadata, labels and annotations as
 * chips, status.conditions as a table and owner references as links that
 * select the owner in the same pane. Everything renders as React text.
 *
 * Kind renderers (overviews/) wrap it: `summary` (status badges and stats)
 * goes under the metadata and `children` (the kind's sections) before the
 * labels. Without children (kinds with no renderer) spec and status are
 * shown as a readable tree, so nothing needs the YAML tab to be read.
 */
export function Overview({
  objRef,
  object,
  onSelect,
  summary,
  children,
}: OverviewProps & { summary?: ReactNode; children?: ReactNode }) {
  const now = useNow()
  const meta = record(object?.metadata)
  const owners = ownersOf(meta)
  const types = useResourceTypes(objRef.cluster, owners.length > 0)

  if (!object) return <p className="p-3 text-xs text-muted-foreground">Loading…</p>

  const created = str(meta.creationTimestamp)
  const labels = stringMap(meta.labels)
  const annotations = visibleAnnotations(meta)
  const conditions = conditionsOf(object)

  const ownerRef = (o: OwnerReference): ObjectRef | null => {
    const gv = splitAPIVersion(o.apiVersion)
    const rt = types?.find((t) => t.kind === o.kind && t.gvr.group === gv.group && t.gvr.version === gv.version)
    if (!rt) return null
    return { cluster: objRef.cluster, gvr: rt.gvr, namespace: rt.namespaced ? objRef.namespace : '', name: o.name }
  }

  return (
    <div className="grid gap-4 p-3 text-xs">
      <dl className="grid grid-cols-[max-content_1fr] gap-x-3 gap-y-1">
        <Field label="Kind">{str(object.kind)}</Field>
        <Field label="Name">{str(meta.name) || objRef.name}</Field>
        {objRef.namespace && <Field label="Namespace">{objRef.namespace}</Field>}
        {created && (
          <Field label="Created">
            <span title={created}>{formatAge(new Date(created), new Date(now))} ago</span>
          </Field>
        )}
        {str(meta.uid) && <Field label="UID">{str(meta.uid)}</Field>}
        {str(meta.resourceVersion) && <Field label="Resource version">{str(meta.resourceVersion)}</Field>}
      </dl>

      {summary}

      {children}

      {!children && object.spec !== undefined && (
        <Section title="Spec">
          <Tree value={object.spec} />
        </Section>
      )}
      {!children && record(object.status) && Object.keys(record(object.status)).some((k) => k !== 'conditions') && (
        <Section title="Status">
          <Tree value={Object.fromEntries(Object.entries(record(object.status)).filter(([k]) => k !== 'conditions'))} />
        </Section>
      )}
      {!children && object.data !== undefined && str(object.kind) !== 'Secret' && (
        <Section title="Data">
          <Tree value={object.data} />
        </Section>
      )}

      <Section title="Labels">
        <Chips entries={labels} empty="No labels" />
      </Section>

      <Section title="Annotations">
        <Chips entries={annotations} empty="No annotations" />
      </Section>

      {owners.length > 0 && (
        <Section title="Owners">
          <ul className="grid gap-1">
            {owners.map((o) => {
              const ref = ownerRef(o)
              const label = `${o.kind} ${o.name}`
              return (
                <li key={o.uid || label}>
                  {ref ? (
                    <button
                      type="button"
                      aria-label={label}
                      className="text-primary underline-offset-2 hover:underline"
                      onClick={() => onSelect(ref)}
                    >
                      <span className="text-muted-foreground">{o.kind}</span> {o.name}
                    </button>
                  ) : (
                    <span>
                      <span className="text-muted-foreground">{o.kind}</span> {o.name}
                    </span>
                  )}
                  {o.controller && <span className="ml-1 text-muted-foreground">(controller)</span>}
                </li>
              )
            })}
          </ul>
        </Section>
      )}

      {conditions.length > 0 && (
        <Section title="Conditions">
          <table aria-label="Conditions" className="w-full border-collapse">
            <thead>
              <tr className="border-b text-left text-muted-foreground">
                <th className="py-1 pr-2 font-medium">Type</th>
                <th className="py-1 pr-2 font-medium">Status</th>
                <th className="py-1 pr-2 font-medium">Reason</th>
                <th className="py-1 font-medium">Message</th>
              </tr>
            </thead>
            <tbody>
              {conditions.map((c) => (
                <tr key={c.type} className="border-b border-border/50 align-top">
                  <td className="py-1 pr-2">{c.type}</td>
                  <td
                    className={cn(
                      'py-1 pr-2',
                      c.status === 'True' && 'text-status-ok',
                      c.status === 'False' && 'text-status-warn',
                    )}
                    title={c.lastTransitionTime || undefined}
                  >
                    {c.status}
                  </td>
                  <td className="py-1 pr-2">{c.reason}</td>
                  <td className="py-1 break-words">{c.message}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </Section>
      )}
    </div>
  )
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 truncate">{children}</dd>
    </>
  )
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="grid gap-1.5">
      <h3 className="font-semibold tracking-wide text-muted-foreground uppercase">{title}</h3>
      {children}
    </section>
  )
}

/** Long annotation values are cut in the chip; the full text is in the title. */
const CHIP_MAX = 80

function Chips({ entries, empty }: { entries: [string, string][]; empty: string }) {
  if (entries.length === 0) return <p className="text-muted-foreground">{empty}</p>
  return (
    <ul className="flex flex-wrap gap-1">
      {entries.map(([k, v]) => {
        const full = `${k}=${v}`
        return (
          <li
            key={k}
            title={full}
            className="max-w-full truncate rounded border bg-muted/50 px-1.5 py-0.5 font-mono text-[11px]"
          >
            {full.length > CHIP_MAX ? `${full.slice(0, CHIP_MAX)}…` : full}
          </li>
        )
      })}
    </ul>
  )
}
