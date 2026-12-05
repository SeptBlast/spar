import { isMac } from '@/features/catalog/keyboard'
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
  theme: Theme
  run: {
    activate(clusterId: string): void
    goToType(gvr: GVR): void
    select(ref: ObjectRef): void
    action(a: IntentAction): void
    nav?(a: NavAction): void
    setTheme(t: Theme): void
    toggleDock(): void
    toggleDebug(): void
    openSettings?(): void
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

const isPods = (g: GVR) => g.group === '' && g.resource === 'pods'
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
        run: () => run.select({ cluster: r.cluster, gvr, namespace: r.namespace, name: r.name }),
      })
    }
  }

  const sel = ctx.selection
  if (sel) {
    const ro = ctx.readOnly ? READ_ONLY : undefined
    const action = (a: IntentAction, title: string, disabled?: string): Command => ({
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
    if (isSecrets(sel.gvr)) out.push({ ...action('edit', 'Reveal secret…', ro), id: 'action:reveal', shortcut: undefined })
    out.push(action('delete', 'Delete…', ro))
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
    out.push(n('next', 'Select next row'), n('prev', 'Select previous row'), n('open', 'Open details'), n('close', 'Close details'), n('search', 'Focus search'))
  }
  out.push(
    { id: 'view:dock', title: 'Toggle dock', group: 'View', keywords: ['logs', 'terminal'], shortcut: SHORTCUTS.dock, run: run.toggleDock },
    { id: 'view:debug', title: 'Toggle debug panel', group: 'View', keywords: ['informers'], shortcut: SHORTCUTS.debug, run: run.toggleDebug },
  )
  if (run.openSettings) {
    out.push({ id: 'view:settings', title: 'Open Settings', group: 'View', keywords: ['preferences', 'kubeconfig', 'config'], shortcut: SHORTCUTS.settings, run: run.openSettings })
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
