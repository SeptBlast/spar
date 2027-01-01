import { actionsFor, WORKLOAD_ACTIONS, type WorkloadAction } from '@/features/actions/workloadActions'
import { NODE_SHELL_DISABLED } from '@/features/actions/useClusterGuards'
import { isMac } from '@/features/catalog/keyboard'
import { hasMultiLogs, isNodes, isPods, MULTI_LOGS_LABEL } from '@/features/shells/kinds'
import { THEMES, type Theme } from '@/features/theme/theme'
import type { IntentAction } from '@/state/intents'
import type { NavAction } from '@/features/keyboard/keyActions'
import type { ClusterInfo, GVR, ObjectRef, ResourceType, Row } from '@/transport/types'

export type CommandGroup = 'Clusters' | 'Resources' | 'Objects' | 'Actions' | 'View'

export interface Command {
  id: string
  title: string
  group: CommandGroup
  keywords: string[]
  /** The keyboard shortcut, shown in the palette. */
  shortcut?: string
  /** Why the command cannot run; it shows but is not selectable. */
  disabled?: string
  run(): void
}

export interface CommandContext {
  clusters: ClusterInfo[]
  /** Resource types of the focused pane's cluster. */
  types: ResourceType[]
  /** The focused pane's resource type. */
  gvr: GVR | null
  /** The focused pane's visible rows. */
  rows: Row[]
  selection: ObjectRef | null
  /** The selection's cluster is read-only. */
  readOnly: boolean
  /** The open Helm release's cluster is read-only. */
  helmReadOnly?: boolean
  /** The selection's cluster has node shells enabled. */
  nodeShell?: boolean
  theme: Theme
  run: {
    activate(clusterId: string): void
    goToType(gvr: GVR): void
    select(ref: ObjectRef): void
    action(a: IntentAction): void
    /** Scale, rollout, CronJob and node actions on the selection. */
    workload?(a: WorkloadAction): void
    /** Logs of every pod of the selected workload or Service. */
    multiLogs?(): void
    /** Logs of every pod matching the focused pane's label selector. */
    selectorLogs?: { selector: string; open(): void }
    debug?(): void
    nodeShell?(): void
    nav?(a: NavAction): void
    setTheme(t: Theme): void
    toggleDock(): void
    showForwards?(): void
    toggleDebug(): void
    openSettings?(): void
    /** The Ask dialog; opening it sends nothing. */
    ask?(): void
    zoom?(dir: 1 | -1 | 0): void
    /** Panes (Task 26). */
    split?(dir: 'h' | 'v'): void
    closePane?(): void
    /** Compare the focused pane's type across live clusters. */
    compare?(): void
    /** Diff the selection against another cluster. */
    compareWith?(): void
    /** Cloud account discovery dialog; opening it runs nothing. */
    cloudAccounts?(): void
    /** Helm views; releases needs a cluster. */
    helmReleases?(): void
    helmCharts?(): void
    /** The drift list, on a cluster with Argo CD or Flux. */
    gitopsDrift?(): void
    /** Security Center views; both need a cluster. */
    securityPosture?(): void
    securityVulnerabilities?(): void
    /** The Cost view; needs a cluster. */
    cost?(): void
    /** The release open in the focused pane. */
    helmRelease?: { name: string; upgrade(): void; uninstall(): void }
  }
}

const MOD = isMac ? '⌘' : 'Ctrl+'
export const SHORTCUTS = {
  palette: `${MOD}K`,
  dock: `${MOD}J`,
  debug: isMac ? '⌘⇧D' : 'Ctrl+Shift+D',
  settings: `${MOD},`,
  next: 'J',
  prev: 'K',
  open: '↵',
  close: 'Esc',
  search: '/',
  edit: 'E',
  logs: 'L',
  shell: 'S',
  delete: '⌃D',
} as const

const READ_ONLY = 'Cluster is read-only'

const isSecrets = (g: GVR) => g.group === '' && g.resource === 'secrets'

/**
 * buildCommands lists what the palette offers (spec §6.7): switch or
 * connect a cluster, go to a resource type, jump to a loaded object,
 * actions on the selection (mutations disabled on read-only clusters),
 * and view commands. Every keymap binding appears with its shortcut.
 */
export function buildCommands(ctx: CommandContext): Command[] {
  const { run } = ctx
  const out: Command[] = []

  for (const c of ctx.clusters) {
    if (c.invalid) continue
    out.push({
      id: `cluster:${c.id}`,
      title: c.name,
      group: 'Clusters',
      keywords: ['cluster', 'context', 'connect', c.server, c.provider],
      run: () => run.activate(c.id),
    })
  }

  for (const t of ctx.types) {
    out.push({
      id: `type:${t.gvr.group}/${t.gvr.resource}`,
      title: t.kind,
      group: 'Resources',
      keywords: [t.gvr.resource, t.gvr.group, String(t.category)],
      run: () => run.goToType(t.gvr),
    })
  }

  const gvr = ctx.gvr
  if (gvr) {
    for (const r of ctx.rows) {
      out.push({
        id: `object:${r.key}`,
        title: r.name,
        group: 'Objects',
        keywords: [r.namespace, gvr.resource],
        run: () =>
          run.select({
            cluster: r.cluster,
            gvr,
            namespace: r.namespace,
            name: r.name,
          }),
      })
    }
  }

  const sel = ctx.selection
  if (sel) {
    const ro = ctx.readOnly ? READ_ONLY : undefined
    const action = (a: Exclude<IntentAction, 'diagnose'>, title: string, disabled?: string): Command => ({
      id: `action:${a}`,
      title,
      group: 'Actions',
      keywords: [sel.name],
      shortcut: SHORTCUTS[a],
      disabled,
      run: () => run.action(a),
    })
    out.push(action('edit', 'Edit YAML'))
    if (isPods(sel.gvr)) out.push(action('logs', 'Logs'), action('shell', 'Shell', ro))
    if (isSecrets(sel.gvr))
      out.push({
        ...action('edit', 'Reveal secret…', ro),
        id: 'action:reveal',
        shortcut: undefined,
      })
    out.push(action('delete', 'Delete…', ro))
    // A read: offered on read-only clusters too.
    out.push({
      id: 'action:diagnose',
      title: `Diagnose ${sel.name}`,
      group: 'Actions',
      keywords: [sel.name, 'ai', 'explain'],
      run: () => run.action('diagnose'),
    })
    const extra = (id: string, title: string, fn: (() => void) | undefined, disabled?: string) => {
      if (fn) out.push({ id: `action:${id}`, title, group: 'Actions', keywords: [sel.name], disabled, run: fn })
    }
    if (hasMultiLogs(sel.gvr)) extra('multilogs', MULTI_LOGS_LABEL, run.multiLogs)
    if (isPods(sel.gvr)) extra('debug', 'Debug…', run.debug, ro)
    if (isNodes(sel.gvr)) extra('node-shell', 'Shell (privileged node shell)', run.nodeShell, ro ?? (ctx.nodeShell ? undefined : NODE_SHELL_DISABLED))
    const workload = run.workload
    if (workload) {
      for (const a of actionsFor(sel.gvr)) {
        out.push({
          id: `action:${a}`,
          title: WORKLOAD_ACTIONS[a].label,
          group: 'Actions',
          keywords: [sel.name],
          disabled: ro,
          run: () => workload(a),
        })
      }
    }
    if (run.compareWith) {
      out.push({
        id: 'action:compare-with',
        title: 'Compare with…',
        group: 'Actions',
        keywords: [sel.name, 'diff', 'cluster'],
        run: run.compareWith,
      })
    }
  }
  if (gvr && run.compare) {
    const kind = ctx.types.find((t) => t.gvr.group === gvr.group && t.gvr.resource === gvr.resource)?.kind ?? gvr.resource
    out.push({
      id: 'view:compare',
      title: `Compare ${kind} across clusters…`,
      group: 'View',
      keywords: ['compare', 'merge', 'clusters'],
      run: run.compare,
    })
  }
  if (run.selectorLogs) {
    const { selector, open } = run.selectorLogs
    out.push({ id: 'view:selector-logs', title: `Logs (all pods matching ${selector})`, group: 'View', keywords: ['selector', 'logs'], run: open })
  }
  if (run.split) {
    const split = run.split
    out.push(
      { id: 'view:split-h', title: 'Split pane right', group: 'View', keywords: ['pane'], shortcut: `${MOD}\\`, run: () => split('h') },
      {
        id: 'view:split-v',
        title: 'Split pane down',
        group: 'View',
        keywords: ['pane'],
        shortcut: isMac ? '⌘⇧\\' : 'Ctrl+Shift+\\',
        run: () => split('v'),
      },
    )
  }
  if (run.closePane) {
    out.push({ id: 'view:close-pane', title: 'Close pane', group: 'View', keywords: ['pane'], shortcut: `${MOD}W`, run: run.closePane })
  }

  const nav = run.nav
  if (nav) {
    const n = (a: NavAction, title: string): Command => ({
      id: `nav:${a}`,
      title,
      group: 'View',
      keywords: [],
      shortcut: SHORTCUTS[a],
      run: () => nav(a),
    })
    out.push(
      n('next', 'Select next row'),
      n('prev', 'Select previous row'),
      n('open', 'Open details'),
      n('close', 'Close details'),
      n('search', 'Focus search'),
    )
  }
  out.push(
    {
      id: 'view:dock',
      title: 'Toggle dock',
      group: 'View',
      keywords: ['logs', 'terminal'],
      shortcut: SHORTCUTS.dock,
      run: run.toggleDock,
    },
    {
      id: 'view:debug',
      title: 'Toggle debug panel',
      group: 'View',
      keywords: ['informers'],
      shortcut: SHORTCUTS.debug,
      run: run.toggleDebug,
    },
  )
  if (run.ask) {
    out.push({ id: 'view:ask', title: 'Ask…', group: 'View', keywords: ['ai', 'question', 'clusters'], run: run.ask })
  }
  if (run.cloudAccounts) {
    out.push({
      id: 'view:cloud-accounts',
      title: 'Connect cloud account… (discover clusters)',
      group: 'View',
      keywords: ['cloud', 'discover', 'eks', 'gke', 'aks', 'aws', 'azure', 'gcp', 'kubeconfig'],
      run: run.cloudAccounts,
    })
  }
  if (run.helmReleases) {
    out.push({ id: 'view:helm-releases', title: 'Helm releases', group: 'View', keywords: ['helm', 'chart'], run: run.helmReleases })
  }
  if (run.helmCharts) {
    out.push({ id: 'view:helm-charts', title: 'Helm charts', group: 'View', keywords: ['helm', 'repository'], run: run.helmCharts })
  }
  if (run.gitopsDrift) {
    out.push({ id: 'view:gitops-drift', title: 'GitOps drift', group: 'View', keywords: ['argo', 'flux', 'sync'], run: run.gitopsDrift })
  }
  if (run.securityPosture) {
    out.push({
      id: 'view:security-posture',
      title: 'Security posture',
      group: 'View',
      keywords: ['security', 'audit', 'findings', 'rbac'],
      run: run.securityPosture,
    })
  }
  if (run.securityVulnerabilities) {
    out.push({
      id: 'view:security-vulnerabilities',
      title: 'Vulnerability reports',
      group: 'View',
      keywords: ['security', 'trivy', 'cve', 'image'],
      run: run.securityVulnerabilities,
    })
  }
  if (run.cost) {
    out.push({ id: 'view:cost', title: 'Cost', group: 'View', keywords: ['price', 'spend', 'requests'], run: run.cost })
  }
  if (run.helmRelease) {
    const { name, upgrade, uninstall } = run.helmRelease
    const disabled = ctx.helmReadOnly ? READ_ONLY : undefined
    out.push(
      { id: 'action:helm-upgrade', title: `Upgrade release ${name}…`, group: 'Actions', keywords: ['helm', name], disabled, run: upgrade },
      { id: 'action:helm-uninstall', title: `Uninstall release ${name}…`, group: 'Actions', keywords: ['helm', name], disabled, run: uninstall },
    )
  }
  if (run.showForwards) {
    out.push({
      id: 'view:port-forwards',
      title: 'Port forwards',
      group: 'View',
      keywords: ['forward', 'tunnel', 'saved'],
      run: run.showForwards,
    })
  }
  if (run.openSettings) {
    out.push({
      id: 'view:settings',
      title: 'Open Settings',
      group: 'View',
      keywords: ['preferences', 'kubeconfig', 'config'],
      shortcut: SHORTCUTS.settings,
      run: run.openSettings,
    })
  }
  if (run.zoom) {
    const zoom = run.zoom
    out.push(
      {
        id: 'view:zoom-in',
        title: 'Increase text size',
        group: 'View',
        keywords: ['font', 'zoom', 'bigger'],
        shortcut: `${MOD}=`,
        run: () => zoom(1),
      },
      {
        id: 'view:zoom-out',
        title: 'Decrease text size',
        group: 'View',
        keywords: ['font', 'zoom', 'smaller'],
        shortcut: `${MOD}-`,
        run: () => zoom(-1),
      },
      {
        id: 'view:zoom-reset',
        title: 'Reset text size',
        group: 'View',
        keywords: ['font', 'zoom', 'default'],
        shortcut: `${MOD}0`,
        run: () => zoom(0),
      },
    )
  }
  for (const t of THEMES) {
    out.push({
      id: `theme:${t}`,
      title: `Theme: ${t[0].toUpperCase()}${t.slice(1)}${ctx.theme === t ? ' (current)' : ''}`,
      group: 'View',
      keywords: ['theme', 'appearance'],
      run: () => run.setTheme(t),
    })
  }
  return out
}
