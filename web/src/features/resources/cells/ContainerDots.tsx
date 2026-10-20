import { cn } from '@/lib/utils'
import type { ContainerState } from '@/transport/types'

export type DotColor = 'green' | 'amber' | 'red' | 'grey'

const RED_WAITING = new Set(['CrashLoopBackOff', 'ImagePullBackOff', 'ErrImagePull', 'CreateContainerConfigError'])

/**
 * containerColor applies the spec §6.5 rules. Green: running and ready.
 * Amber: running but not ready, or waiting (ContainerCreating,
 * PodInitializing and any other non-error reason). Red: an error wait
 * reason, or terminated with a non-zero exit code. Grey: terminated with
 * exit code 0 (a completed init container), or not reported yet. A native
 * sidecar init container is coloured like a main container; any other
 * running init container is still initialising, so amber.
 */
export function containerColor(c: ContainerState): DotColor {
  switch (c.state) {
    case 'running':
      if (c.init && !c.sidecar) return 'amber'
      return c.ready ? 'green' : 'amber'
    case 'waiting':
      return RED_WAITING.has(c.reason) ? 'red' : 'amber'
    case 'terminated':
      return c.exitCode === 0 ? 'grey' : 'red'
    default:
      return 'grey'
  }
}

const DOT_CLASS: Record<DotColor, string> = {
  green: 'bg-status-ok',
  amber: 'bg-status-warn',
  red: 'bg-status-error',
  grey: 'bg-muted-foreground/50',
}

/** containerTitle is the hover text: name, state, reason, exit code, restarts. */
export function containerTitle(c: ContainerState): string {
  let s = `${c.name}: ${c.state || 'not started'}`
  if (c.reason) s += ` (${c.reason})`
  if (c.state === 'running' && c.ready) s += ', ready'
  if (c.state === 'terminated') s += `, exit code ${c.exitCode}`
  s += `, ${c.restarts} ${c.restarts === 1 ? 'restart' : 'restarts'}`
  return s
}

/**
 * ContainerDots draws one circle per container in pod-spec order, init
 * containers first and separated from the main ones by a thin divider.
 */
export function ContainerDots({ containers }: { containers: ContainerState[] | undefined }) {
  const list = containers ?? []
  const inits = list.filter((c) => c.init)
  const mains = list.filter((c) => !c.init)
  const dot = (c: ContainerState) => {
    const color = containerColor(c)
    const title = containerTitle(c)
    return (
      <span
        key={`${c.init ? 'i' : 'c'}:${c.name}`}
        data-testid="container-dot"
        data-name={c.name}
        data-color={color}
        role="img"
        aria-label={title}
        title={title}
        className={cn('inline-block size-2.5 shrink-0 rounded-full', DOT_CLASS[color])}
      />
    )
  }
  return (
    <span className="flex items-center gap-1">
      {inits.map(dot)}
      {inits.length > 0 && mains.length > 0 && (
        <span data-testid="container-divider" aria-hidden className="mx-0.5 h-3 w-px shrink-0 bg-border" />
      )}
      {mains.map(dot)}
    </span>
  )
}
