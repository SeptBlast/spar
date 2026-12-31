import { ArrowRightLeft, FileText, SquareChevronRight, SquareTerminal } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import { containerColor, containerTitle } from '@/features/resources/cells/ContainerDots'
import { isAccelerator } from '@/lib/accelerators'
import { cn } from '@/lib/utils'
import type { Usage } from '@/transport/types'
import { list, num, record, str, strings, type Obj } from '../fields'
import { Collapsible } from './Collapsible'
import { containerState, count, describeState, envFromSource, envReference, shellJoin } from './podFormat'
import { ProbeChips } from './ProbeChips'
import { Chip, Prop, PropertiesTable } from './PropertiesTable'

/** Why a port's Forward… button is disabled, besides a read-only cluster. */
export const TCP_ONLY_TOOLTIP = 'Only TCP ports can be forwarded'
export const NO_POD_TOOLTIP = 'A template has no pod to forward to'

const DOT_CLASS = {
  green: 'bg-status-ok',
  amber: 'bg-status-warn',
  red: 'bg-status-error',
  grey: 'bg-muted-foreground/50',
} as const

function ResourceChips({ values, testId }: { values: Obj; testId: string }) {
  const entries = Object.entries(values).sort(([a], [b]) => {
    // Accelerators first: GPU-first display (spec §4.9).
    const d = Number(isAccelerator(b)) - Number(isAccelerator(a))
    return d || a.localeCompare(b)
  })
  if (entries.length === 0) return null
  return (
    <ul data-testid={testId} className="flex flex-wrap gap-1">
      {entries.map(([k, v]) => {
        const accel = isAccelerator(k)
        return (
          <Chip
            key={k}
            data-accelerator={accel ? 'true' : undefined}
            className={cn(accel && 'border-primary/60 font-semibold text-primary')}
          >
            {`${k}: ${str(v)}`}
          </Chip>
        )
      })}
    </ul>
  )
}

const PROBES: [string, string][] = [
  ['livenessProbe', 'Liveness'],
  ['readinessProbe', 'Readiness'],
  ['startupProbe', 'Startup'],
]

/**
 * ContainerSection is one container of the Pod detail (spec §6.6): a
 * status circle (the table's colour rules), status and last status, image,
 * ports with a Forward… button (TCP only; a mutate action), environment and
 * mounts (collapsed, with counts), probe chips, command, arguments,
 * requests and limits (accelerators marked), and its charts. Logs and
 * Shell open this container in the dock (Shell is a mutate action).
 */
export function ContainerSection({
  spec,
  status,
  usage,
  charts,
  init,
  now,
  readOnly,
  onLogs,
  onShell,
  onForward,
}: {
  spec: Obj
  status: Obj | undefined
  /** Current use from metrics-server; absent for templates and unsampled containers. */
  usage?: Usage
  /** The container's time-range charts; absent for templates. */
  charts?: ReactNode
  init: boolean
  now: Date
  /** Absent (with onLogs/onShell) for a pod template: there is no pod to open. */
  readOnly?: boolean
  onLogs?(container: string): void
  /** Opens a shell; `command` runs instead of the default shell. */
  onShell?(container: string, command?: string[]): void
  /** Opens the port-forward dialog with `port` (name or number) chosen. */
  onForward?(port: string): void
}) {
  const name = str(spec.name)
  const cs = containerState(spec, status, init)
  const color = containerColor(cs)
  const title = containerTitle(cs)
  const ports = list(spec.ports)
  const env = list(spec.env)
  const envFrom = list(spec.envFrom)
  const mounts = list(spec.volumeMounts)
  const resources = record(spec.resources)
  const requests = record(resources.requests)
  const limits = record(resources.limits)
  const command = strings(spec.command)
  const args = strings(spec.args)
  const statusText = status
    ? describeState(record(status.state), now, cs.state === 'running' ? cs.ready : undefined)
    : ''
  const template = !onLogs
  const [runOpen, setRunOpen] = useState(false)

  return (
    <section aria-label={`Container ${name}`} className="grid gap-2 rounded border p-2">
      <h4 className="flex items-center gap-2 font-semibold">
        <span
          data-testid="container-status"
          data-color={color}
          role="img"
          aria-label={title}
          title={title}
          className={cn('inline-block size-2.5 shrink-0 rounded-full', DOT_CLASS[color])}
        />
        <span className="truncate">{name}</span>
        {cs.sidecar && <span className="font-normal text-muted-foreground">sidecar</span>}
        {onLogs && onShell && (
          <span className="ml-auto flex gap-0.5 font-normal">
            <Button
              size="icon-xs"
              variant="ghost"
              aria-label={`Logs ${name}`}
              title={`Logs of ${name}`}
              onClick={() => onLogs(name)}
            >
              <FileText aria-hidden />
            </Button>
            <GuardedButton
              size="icon-xs"
              variant="ghost"
              readOnly={!!readOnly}
              aria-label={`Shell ${name}`}
              title={readOnly ? undefined : `Shell in ${name}`}
              onClick={() => onShell(name)}
            >
              <SquareTerminal aria-hidden />
            </GuardedButton>
            <GuardedButton
              size="icon-xs"
              variant="ghost"
              readOnly={!!readOnly}
              aria-label={`Run command in ${name}`}
              aria-expanded={runOpen}
              title={readOnly ? undefined : `Run a command in ${name} (for images without bash or sh)`}
              onClick={() => setRunOpen((o) => !o)}
            >
              <SquareChevronRight aria-hidden />
            </GuardedButton>
          </span>
        )}
      </h4>
      {runOpen && onShell && (
        <form
          className="flex gap-1"
          onSubmit={(e) => {
            e.preventDefault()
            // shortcut: split on whitespace, no shell quoting; enough for `/busybox/sh` or `python3`.
            const cmd = String(new FormData(e.currentTarget).get('command') ?? '').trim().split(/\s+/).filter(Boolean)
            if (cmd.length === 0) return
            setRunOpen(false)
            onShell(name, cmd)
          }}
        >
          <input
            name="command"
            aria-label={`Command for ${name}`}
            autoFocus
            placeholder="/busybox/sh"
            className="h-6 min-w-0 flex-1 rounded border border-input bg-transparent px-1.5 font-mono text-xs outline-none focus-visible:border-ring"
          />
          <Button type="submit" size="xs" variant="outline">
            Run
          </Button>
        </form>
      )}
      <PropertiesTable>
        {!template && <Prop label="Status">{statusText || 'Waiting (not reported yet)'}</Prop>}
        <Prop label="Last Status">{status ? describeState(record(status.lastState), now) : ''}</Prop>
        <Prop label="Restarts">{status ? String(cs.restarts) : ''}</Prop>
        <Prop label="Image">{str(spec.image)}</Prop>
        <Prop label="Image Pull Policy">{str(spec.imagePullPolicy)}</Prop>
        {ports.length > 0 && (
          <Prop label="Ports">
            <ul className="grid gap-1">
              {ports.map((p) => {
                const port = `${num(p.containerPort, 0)}/${str(p.protocol) || 'TCP'}`
                const host = p.hostPort ? ` (host ${num(p.hostPort, 0)})` : ''
                const text = `${str(p.name) ? `${str(p.name)}: ` : ''}${port}${host}`
                const refusal = !onForward
                  ? NO_POD_TOOLTIP
                  : (str(p.protocol) || 'TCP') !== 'TCP'
                    ? TCP_ONLY_TOOLTIP
                    : readOnly
                      ? READ_ONLY_TOOLTIP
                      : undefined
                return (
                  <li key={text} className="flex items-center gap-2">
                    <span className="font-mono">{text}</span>
                    <span className="inline-flex" title={refusal}>
                      <Button
                        size="xs"
                        variant="outline"
                        disabled={!!refusal}
                        aria-label={`Forward… ${text}`}
                        onClick={() => onForward?.(str(p.name) || String(num(p.containerPort, 0)))}
                      >
                        <ArrowRightLeft aria-hidden />
                        Forward…
                      </Button>
                    </span>
                  </li>
                )
              })}
            </ul>
          </Prop>
        )}
        {env.length > 0 && (
          <Prop label="Environment">
            <Collapsible label={count(env.length, 'Environment Variable')}>
              <ul className="grid gap-0.5">
                {env.map((e, i) => {
                  const n = str(e.name)
                  const ref = e.valueFrom !== undefined
                  return (
                    <li
                      key={`${n}-${i}`}
                      data-testid={`env-${n}`}
                      className="grid grid-cols-[minmax(0,max-content)_minmax(0,1fr)] gap-x-2"
                    >
                      <span className="font-mono">{n}</span>
                      <span className={cn('min-w-0 break-words font-mono', ref && 'text-muted-foreground italic')}>
                        {ref ? envReference(record(e.valueFrom)) : str(e.value)}
                      </span>
                    </li>
                  )
                })}
              </ul>
            </Collapsible>
          </Prop>
        )}
        {envFrom.length > 0 && (
          <Prop label="Env From">
            <ul className="grid gap-0.5">
              {envFrom.map((s, i) => (
                <li key={i} className="font-mono">
                  {envFromSource(s)}
                </li>
              ))}
            </ul>
          </Prop>
        )}
        {mounts.length > 0 && (
          <Prop label="Mounts">
            <Collapsible label={count(mounts.length, 'Mount')}>
              <ul className="grid gap-0.5">
                {mounts.map((m) => {
                  const sub = str(m.subPath) || str(m.subPathExpr)
                  return (
                    <li key={str(m.mountPath)} className="flex flex-wrap items-center gap-x-2">
                      <span className="font-mono">{str(m.mountPath)}</span>
                      <span className="text-muted-foreground">
                        from {str(m.name)}
                        {sub ? ` (${sub})` : ''}
                      </span>
                      <span
                        className={cn('rounded border px-1 text-[10px]', m.readOnly === true && 'text-status-warn')}
                      >
                        {m.readOnly === true ? 'ro' : 'rw'}
                      </span>
                    </li>
                  )
                })}
              </ul>
            </Collapsible>
          </Prop>
        )}
        {PROBES.map(([field, label]) =>
          spec[field] ? (
            <Prop key={field} label={label}>
              <ProbeChips name={label} probe={record(spec[field])} />
            </Prop>
          ) : null,
        )}
        <Prop label="Command">{command.length > 0 ? shellJoin(command) : ''}</Prop>
        <Prop label="Arguments">{args.length > 0 ? shellJoin(args) : ''}</Prop>
        <Prop label="Usage">{usage ? `CPU ${usage.cpu} · Memory ${usage.memory}` : ''}</Prop>
        <Prop label="Requests">
          {Object.keys(requests).length > 0 ? <ResourceChips values={requests} testId="requests" /> : null}
        </Prop>
        <Prop label="Limits">
          {Object.keys(limits).length > 0 ? <ResourceChips values={limits} testId="limits" /> : null}
        </Prop>
      </PropertiesTable>
      {charts}
    </section>
  )
}
