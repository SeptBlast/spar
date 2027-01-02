import { useMemo, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useDockStore } from '@/app/spar'
import {
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandShortcut,
} from '@/components/ui/command'
import { defaultFilter } from 'cmdk'
import { useActionRequest } from '@/features/actions/actionStore'
import { useClusterGuards, useNodeShellEnabled } from '@/features/actions/useClusterGuards'
import { useAskDialog } from '@/features/ai/askStore'
import { useCloudDialog } from '@/features/cloud/cloudStore'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { isPods, workloadSource } from '@/features/shells/kinds'
import { servesGitOps } from '@/features/gitops/kinds'
import { useHelm } from '@/features/helm/helmStore'
import { runNav } from '@/features/keyboard/keyActions'
import { useDiscovery } from '@/features/nav/discovery'
import { hasTrivyReports } from '@/features/nav/navModel'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { useTheme } from '@/features/theme/theme'
import { useIntents } from '@/state/intents'
import { usePanes } from '@/state/panes'
import { useVisibleRows } from '@/state/visibleRows'
import { buildCommands, type Command, type CommandGroup as Group } from './commands'

const GROUPS: Group[] = ['Actions', 'Objects', 'Resources', 'Clusters', 'View']
/** Object jumps listed at once; the rest are reached by typing more. */
const MAX_OBJECTS = 50

/**
 * CommandPalette is the ⌘K dialog (spec §6.7) over buildCommands. Object
 * jumps only list once the user types (a pane can hold thousands of rows).
 * Disabled commands show their reason.
 */
export function CommandPalette({
  open,
  onOpenChange,
  onToggleDebug,
  onOpenSettings,
  onCompare,
  onCompareWith,
}: {
  open: boolean
  onOpenChange(open: boolean): void
  onToggleDebug(): void
  onOpenSettings(): void
  /** Compare the focused pane's type across clusters. */
  onCompare(): void
  /** Diff the focused pane's selection with another cluster. */
  onCompareWith(): void
}) {
  const clusters = useClusterStore()
  const dock = useDockStore()
  const infos = useStore(clusters, (s) => s.clusters)
  const paneId = usePanes((s) => s.focused)
  const pane = usePanes((s) => s.panes.find((p) => p.id === s.focused))
  const cluster = usePaneCluster(paneId)
  const usable = useClusterUsable(cluster)
  const types = useDiscovery(cluster, usable)?.types
  const rows = useVisibleRows((s) => s.byPane[paneId])
  const selection = pane?.selection ?? null
  const { readOnly } = useClusterGuards(selection?.cluster ?? cluster)
  const nodeShell = useNodeShellEnabled(selection?.cluster ?? cluster)
  const theme = useTheme((s) => s.theme)
  const openRelease = useHelm((s) => s.selected[paneId])
  // Only the release on screen: the pane shows releases of that cluster.
  const release = pane?.view === 'helm-releases' && openRelease?.cluster === cluster ? openRelease : null
  const { readOnly: helmReadOnly } = useClusterGuards(release?.cluster)
  const [query, setQuery] = useState('')

  const commands = useMemo(() => {
    if (!open) return []
    const { update, setDetailOpen } = usePanes.getState()
    // A selector's logs need one namespace to watch.
    const selector = pane?.labelSelector?.trim()
    const namespace = pane?.namespaces?.length === 1 ? pane.namespaces[0] : undefined
    const gvr = pane?.view === 'resources' ? (pane.gvr ?? null) : null
    return buildCommands({
      clusters: infos,
      types: types ?? [],
      gvr,
      nodeShell,
      rows: rows ?? [],
      selection,
      readOnly,
      helmReadOnly,
      theme,
      run: {
        helmReleases: cluster
          ? () => {
              useHelm.getState().select(paneId, null)
              update(paneId, { cluster, view: 'helm-releases' })
            }
          : undefined,
        helmCharts: () => update(paneId, { view: 'helm-charts' }),
        gitopsDrift:
          cluster && types && servesGitOps(types)
            ? () => update(paneId, { cluster, view: 'gitops-drift' })
            : undefined,
        securityPosture: cluster ? () => update(paneId, { cluster, view: 'security-posture' }) : undefined,
        securityVulnerabilities:
          cluster && types && hasTrivyReports(types)
            ? () => update(paneId, { cluster, view: 'security-vulnerabilities' })
            : undefined,
        cost: cluster ? () => update(paneId, { cluster, view: 'cost' }) : undefined,
        ask: () => useAskDialog.getState().setOpen(true),
        cloudAccounts: () => useCloudDialog.getState().setOpen(true),
        helmRelease: release
          ? {
              name: release.name,
              upgrade: () => useHelm.getState().open({ kind: 'upgrade', release }),
              uninstall: () => useHelm.getState().open({ kind: 'uninstall', release }),
            }
          : undefined,
        activate: (id) => void clusters.getState().activate(id),
        goToType: (gvr) => {
          if (cluster) update(paneId, { cluster, view: 'resources', gvr, selection: null })
        },
        select: (ref) => update(paneId, { selection: ref }),
        action: (a) => {
          setDetailOpen(true)
          useIntents.getState().send(paneId, a)
        },
        workload: (a) => {
          if (selection) useActionRequest.getState().open(a, [selection])
        },
        multiLogs: () => {
          if (selection) void dock.getState().openMultiLogs(selection, workloadSource(selection))
        },
        selectorLogs:
          cluster && gvr && isPods(gvr) && selector && namespace
            ? {
                selector,
                open: () =>
                  void dock
                    .getState()
                    .openMultiLogs({ cluster, gvr, namespace, name: '' }, { resource: '', name: '', selector }),
              }
            : undefined,
        debug: () => {
          if (selection) useActionRequest.getState().open('debug', [selection])
        },
        nodeShell: () => {
          if (selection) void dock.getState().openNodeShell(selection)
        },
        nav: runNav,
        setTheme: (t) => useTheme.getState().setTheme(t),
        toggleDock: () => dock.getState().toggle(),
        showForwards: () => dock.getState().showForwards(),
        toggleDebug: onToggleDebug,
        openSettings: onOpenSettings,
        zoom: (d) => useTheme.getState().zoom(d),
        split: (dir) => usePanes.getState().split(paneId, dir),
        closePane: usePanes.getState().panes.length > 1 ? () => usePanes.getState().closePane(paneId) : undefined,
        compare: onCompare,
        compareWith: onCompareWith,
      },
    })
  }, [
    open,
    infos,
    types,
    pane,
    rows,
    selection,
    readOnly,
    nodeShell,
    release,
    helmReadOnly,
    theme,
    clusters,
    cluster,
    paneId,
    dock,
    onToggleDebug,
    onOpenSettings,
    onCompare,
    onCompareWith,
  ])

  const grouped = useMemo(() => {
    const q = query.trim().toLowerCase()
    const out = new Map<Group, Command[]>()
    let objects = 0
    for (const c of commands) {
      if (c.group === 'Objects') {
        if (!q || objects >= MAX_OBJECTS || !c.title.toLowerCase().includes(q)) continue
        objects++
      }
      out.set(c.group, [...(out.get(c.group) ?? []), c])
    }
    return out
  }, [commands, query])

  // cmdk 1.1.1 does not reorder groups (it looks them up by an id that is not
  // their data-value), so they are ordered here by their best item.
  const order = useMemo(() => {
    if (!query) return GROUPS
    const best = (g: Group) =>
      Math.max(0, ...(grouped.get(g) ?? []).map((c) => defaultFilter(`${c.title} ${c.id}`, query, c.keywords ?? [])))
    const scores = new Map(GROUPS.map((g) => [g, best(g)]))
    return GROUPS.toSorted((a, b) => scores.get(b)! - scores.get(a)!)
  }, [grouped, query])

  const close = (o: boolean) => {
    if (!o) setQuery('')
    onOpenChange(o)
  }

  return (
    <CommandDialog open={open} onOpenChange={close} title="Command palette" description="Run a command or jump to an object">
      <CommandInput placeholder="Type a command, resource or object…" value={query} onValueChange={setQuery} />
      <CommandList>
        <CommandEmpty>No matches.</CommandEmpty>
        {order.map((g) => {
          const items = grouped.get(g)
          if (!items?.length) return null
          return (
            <CommandGroup key={g} heading={g}>
              {items.map((c) => (
                <CommandItem
                  key={c.id}
                  value={`${c.title} ${c.id}`}
                  keywords={c.keywords}
                  disabled={!!c.disabled}
                  onSelect={() => {
                    close(false)
                    c.run()
                  }}
                >
                  <span className="truncate">{c.title}</span>
                  {c.disabled && <span className="text-xs text-muted-foreground">{c.disabled}</span>}
                  {c.shortcut && <CommandShortcut>{c.shortcut}</CommandShortcut>}
                </CommandItem>
              ))}
            </CommandGroup>
          )
        })}
      </CommandList>
    </CommandDialog>
  )
}
