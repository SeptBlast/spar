import { useClusterListPrefs, type ClusterSort } from '@/features/catalog/listPrefs'
import type { DockSnapshot, DockStore } from '@/features/dock/dockStore'
import { THEMES, useTheme, type Theme } from '@/features/theme/theme'
import { useUpdates } from '@/features/updates/updateStore'
import { COLUMN_MAX_WIDTH, COLUMN_MIN_WIDTH, MAX_PANES, newPane, usePanes, type Pane, type PanesState } from './panes'

export const WORKSPACE_KEY = 'spar.workspace.v1'
const SAVE_DEBOUNCE_MS = 500

/**
 * The persisted workspace (spec §6.7). Clusters are not reconnected on
 * launch (no implicit contact, ADR 0008): panes keep their cluster and show
 * the Connect placeholder until the user connects. Dock tabs come back as
 * Reconnect placeholders, never as live sessions. Pane history is not kept.
 */
export interface Workspace {
  v: 1
  panes: Pane[]
  focused: string
  navExpanded: PanesState['navExpanded']
  columnWidths: PanesState['columnWidths']
  detailWidth: number
  detailOpen: boolean
  /** Split direction and pane sizes (absent in older saves). */
  splitDir?: PanesState['splitDir']
  paneSizes?: PanesState['paneSizes']
  dock: DockSnapshot
  theme: Theme
  /** Text size multiplier; absent in older saves (1). */
  fontScale?: number
  /** Cluster list preferences (absent in older saves). */
  clusterSort?: ClusterSort
  hideUnreachable?: boolean
  /** Update check opt-in and its bookkeeping (absent in older saves: off). */
  checkForUpdates?: boolean
  /** When the last check started, in epoch milliseconds. */
  lastCheckedAt?: number
  dismissedVersion?: string
}

export function snapshotWorkspace(dock: DockStore): Workspace {
  const p = usePanes.getState()
  return {
    v: 1,
    panes: p.panes,
    focused: p.focused,
    navExpanded: p.navExpanded,
    columnWidths: p.columnWidths,
    detailWidth: p.detailWidth,
    detailOpen: p.detailOpen,
    splitDir: p.splitDir,
    paneSizes: p.paneSizes,
    dock: dock.getState().serialize(),
    theme: useTheme.getState().theme,
    fontScale: useTheme.getState().fontScale,
    clusterSort: useClusterListPrefs.getState().sort,
    hideUnreachable: useClusterListPrefs.getState().hideUnreachable,
    checkForUpdates: useUpdates.getState().checkForUpdates,
    lastCheckedAt: useUpdates.getState().lastCheckedAt,
    dismissedVersion: useUpdates.getState().dismissedVersion,
  }
}

const isObj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v)

const isGVR = (v: unknown) =>
  isObj(v) && typeof v.group === 'string' && typeof v.version === 'string' && typeof v.resource === 'string'
const isStrings = (v: unknown) => Array.isArray(v) && v.every((x) => typeof x === 'string')

const isRef = (v: unknown) =>
  isObj(v) && typeof v.cluster === 'string' && typeof v.name === 'string' && typeof v.namespace === 'string' && isGVR(v.gvr)
const optStr = (v: unknown) => v === undefined || typeof v === 'string'
const optStrings = (v: unknown) => v === undefined || isStrings(v)

// Every field restoreWorkspace spreads over newPane is checked: a wrong type
// from an edited or corrupt save would otherwise crash the first render.
function validPane(v: unknown): v is Pane {
  if (!isObj(v) || typeof v.id !== 'string' || typeof v.cluster !== 'string') return false
  if (!['resources', 'overview', 'applications', 'helm-releases', 'helm-charts', 'gitops-drift', 'security-posture', 'security-vulnerabilities', 'cost'].includes(v.view as string)) return false
  if (v.gvr != null && !isGVR(v.gvr)) return false
  if (v.selection != null && !isRef(v.selection)) return false
  if (v.sort != null && !(isObj(v.sort) && typeof v.sort.column === 'string' && typeof v.sort.desc === 'boolean')) return false
  if (![v.namespaces, v.hiddenColumns, v.shownColumns, v.compareClusters].every(optStrings)) return false
  if (![v.labelSelector, v.search, v.gpuFilter, v.linkGroup].every(optStr)) return false
  return v.locked === undefined || typeof v.locked === 'boolean'
}

const isMultiSource = (v: unknown) =>
  isObj(v) && typeof v.resource === 'string' && typeof v.name === 'string' && typeof v.selector === 'string'

function validDock(v: unknown): v is DockSnapshot {
  return (
    isObj(v) &&
    typeof v.height === 'number' &&
    Array.isArray(v.tabs) &&
    v.tabs.every(
      (t) =>
        isObj(t) &&
        typeof t.id === 'string' &&
        (t.kind === 'logs' || t.kind === 'exec' || (t.kind === 'multilogs' && isMultiSource(t.multi))) &&
        typeof t.title === 'string' &&
        typeof t.cluster === 'string' &&
        typeof t.container === 'string' &&
        Array.isArray(t.containers) &&
        t.containers.every((c) => isObj(c) && typeof c.name === 'string') &&
        optStrings(t.command) &&
        isRef(t.ref),
    )
  )
}

/** Keep only entries whose values pass `ok`. */
function record<T>(v: unknown, ok: (x: unknown) => x is T): Record<string, T> {
  if (!isObj(v)) return {}
  return Object.fromEntries(Object.entries(v).filter(([, x]) => ok(x))) as Record<string, T>
}
const isFiniteNum = (x: unknown): x is number => typeof x === 'number' && Number.isFinite(x)
const isStringList = (x: unknown): x is string[] => isStrings(x)

function columnWidths(v: unknown): Workspace['columnWidths'] {
  const out: Workspace['columnWidths'] = {}
  for (const [k, cols] of Object.entries(record(v, isObj))) {
    out[k] = Object.fromEntries(
      Object.entries(record(cols, isFiniteNum)).map(([c, px]) => [c, Math.min(COLUMN_MAX_WIDTH, Math.max(COLUMN_MIN_WIDTH, px))]),
    )
  }
  return out
}

/**
 * loadWorkspace reads the saved workspace, or null when there is none or
 * it is unreadable (bad JSON, another version, a wrong shape). Never throws.
 */
export function loadWorkspace(storage: Storage): Workspace | null {
  let raw: unknown
  try {
    const text = storage.getItem(WORKSPACE_KEY)
    if (text === null) return null
    raw = JSON.parse(text)
  } catch {
    return null
  }
  if (!isObj(raw) || raw.v !== 1) return null
  if (!Array.isArray(raw.panes) || raw.panes.length === 0 || raw.panes.length > MAX_PANES || !raw.panes.every(validPane)) return null
  if (new Set(raw.panes.map((p) => p.id)).size !== raw.panes.length) return null
  if (!validDock(raw.dock)) return null
  return {
    v: 1,
    panes: raw.panes,
    focused: typeof raw.focused === 'string' ? raw.focused : raw.panes[0].id,
    navExpanded: record(raw.navExpanded, isStringList),
    columnWidths: columnWidths(raw.columnWidths),
    detailWidth: typeof raw.detailWidth === 'number' ? raw.detailWidth : NaN,
    detailOpen: raw.detailOpen !== false,
    splitDir: raw.splitDir === 'v' ? 'v' : 'h',
    paneSizes: record(raw.paneSizes, isFiniteNum) as Workspace['paneSizes'],
    dock: raw.dock,
    theme: THEMES.includes(raw.theme as Theme) ? (raw.theme as Theme) : 'system',
    fontScale: isFiniteNum(raw.fontScale) ? raw.fontScale : 1,
    clusterSort: raw.clusterSort === 'name' ? 'name' : 'source',
    hideUnreachable: raw.hideUnreachable === true,
    checkForUpdates: raw.checkForUpdates === true,
    lastCheckedAt: isFiniteNum(raw.lastCheckedAt) ? raw.lastCheckedAt : undefined,
    dismissedVersion: typeof raw.dismissedVersion === 'string' ? raw.dismissedVersion : undefined,
  }
}

export function saveWorkspace(storage: Storage, ws: Workspace) {
  try {
    storage.setItem(WORKSPACE_KEY, JSON.stringify(ws))
  } catch {
    // Quota or a disabled storage: the workspace is simply not saved.
  }
}

/** restoreWorkspace applies a loaded workspace to the stores. */
export function restoreWorkspace(ws: Workspace, dock: DockStore) {
  // Fill fields added after the save with their defaults.
  const panes = ws.panes.map((p) => ({ ...newPane(p.id), ...p }))
  const p = usePanes.getState()
  usePanes.setState({
    panes,
    focused: panes.some((x) => x.id === ws.focused) ? ws.focused : panes[0].id,
    navExpanded: ws.navExpanded,
    columnWidths: ws.columnWidths,
    detailOpen: ws.detailOpen,
    splitDir: ws.splitDir ?? 'h',
    paneSizes: ws.paneSizes ?? {},
    history: {},
  })
  if (Number.isFinite(ws.detailWidth)) p.setDetailWidth(ws.detailWidth)
  dock.getState().hydrate(ws.dock)
  useTheme.getState().setTheme(ws.theme)
  useTheme.getState().setFontScale(ws.fontScale ?? 1)
  useClusterListPrefs.getState().setSort(ws.clusterSort ?? 'source')
  useClusterListPrefs.getState().setHideUnreachable(ws.hideUnreachable ?? false)
  useUpdates.setState({
    checkForUpdates: ws.checkForUpdates ?? false,
    lastCheckedAt: ws.lastCheckedAt,
    dismissedVersion: ws.dismissedVersion,
  })
}

/**
 * startWorkspacePersistence restores the saved workspace, then saves it
 * (debounced) whenever the panes, dock or theme change. Returns a stop
 * function that flushes a pending save.
 */
export function startWorkspacePersistence(dock: DockStore, storage: Storage = localStorage): () => void {
  const ws = loadWorkspace(storage)
  if (ws) restoreWorkspace(ws, dock)
  let timer: ReturnType<typeof setTimeout> | undefined
  const save = () => {
    clearTimeout(timer)
    timer = undefined
    saveWorkspace(storage, snapshotWorkspace(dock))
  }
  const schedule = () => {
    clearTimeout(timer)
    timer = setTimeout(save, SAVE_DEBOUNCE_MS)
  }
  const unsubs = [
    usePanes.subscribe(schedule),
    dock.subscribe(schedule),
    useTheme.subscribe(schedule),
    useClusterListPrefs.subscribe(schedule),
    useUpdates.subscribe(schedule),
  ]
  const flush = () => {
    if (timer !== undefined) save()
  }
  window.addEventListener('beforeunload', flush)
  return () => {
    flush()
    window.removeEventListener('beforeunload', flush)
    for (const u of unsubs) u()
  }
}
