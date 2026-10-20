import { ChevronRight } from 'lucide-react'
import { useEffect, useMemo, useState, type KeyboardEvent, type ReactNode } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { firstChildTreeItem, parentTreeItem, useTreeFocus } from '@/features/catalog/treeContext'
import { STATE_LABEL } from '@/features/clusters/health'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { cn } from '@/lib/utils'
import { usePanes, type Pane } from '@/state/panes'
import { toSparError, type SparError } from '@/transport/transport'
import type { ResourceType } from '@/transport/types'
import { buildNav, sameGVR, type NavNode } from './navModel'

const EMPTY: string[] = []

/** The catalog tree level of the navigation's top entries (source 1, cluster 2). */
const TOP_LEVEL = 3

const navKey = (cluster: string, id: string) => `n:${cluster}:${id}`

/**
 * useResourceTypes loads discovery for a cluster, only while the cluster is
 * usable (live and ready or degraded). It never connects: connecting is a
 * user action on the cluster row.
 */
function useResourceTypes(cluster: string, usable: boolean) {
  const transport = useTransport()
  const [result, setResult] = useState<{
    cluster: string
    types: ResourceType[]
    error: SparError | null
  } | null>(null)
  useEffect(() => {
    if (!usable) return
    let cancelled = false
    transport.call('ListResourceTypes', cluster).then(
      (types) => !cancelled && setResult({ cluster, types: types ?? [], error: null }),
      (e: unknown) => !cancelled && setResult({ cluster, types: [], error: toSparError(e) }),
    )
    return () => {
      cancelled = true
    }
  }, [transport, cluster, usable])
  return result && result.cluster === cluster ? result : null
}

/**
 * NavTree is the per-cluster navigation tree (spec §6.4), rendered in the
 * catalog tree under an expanded cluster. Its entries come from discovery
 * (navModel.buildNav). Folder expand state is kept per cluster in the
 * workspace store; selecting an entry opens it in the focused pane.
 *
 * It renders treeitems (<li>) for the catalog's role=group and joins the
 * catalog's keyboard tree: ↑/↓ are handled by the catalog; → expands a
 * folder or enters it, ← collapses or goes to the parent, Enter/Space opens.
 */
export function NavTree({ clusterId }: { clusterId: string }) {
  const clusters = useClusterStore()
  const info = useStore(clusters, (s) => s.clusters.find((c) => c.id === clusterId))
  const usable = useClusterUsable(clusterId)
  const result = useResourceTypes(clusterId, usable)
  const nav = useMemo(() => (result ? buildNav(result.types) : []), [result])

  if (!usable) {
    const text =
      info?.state === 'connecting'
        ? 'Connecting…'
        : `Not connected (${STATE_LABEL[info?.state ?? 'disconnected']}). Click the cluster to connect.`
    return <Message>{text}</Message>
  }
  if (!result) return <Message>Loading…</Message>
  if (result.error) return <Message error>Could not load resource types: {result.error.message}</Message>
  if (nav.length === 0) return <Message>No browsable resource types.</Message>
  return <NavItems cluster={clusterId} nodes={nav} level={TOP_LEVEL} />
}

function Message({ children, error }: { children: ReactNode; error?: boolean }) {
  return (
    <li
      role="presentation"
      className={cn('py-1 pr-2 text-[11px]', error ? 'text-status-error' : 'text-muted-foreground')}
    >
      {children}
    </li>
  )
}

function NavItems({ cluster, nodes, level }: { cluster: string; nodes: NavNode[]; level: number }) {
  return nodes.map((n) => <NavItem key={n.id} cluster={cluster} node={n} level={level} />)
}

function isSelected(pane: Pane | undefined, focusedCluster: string | null, cluster: string, node: NavNode): boolean {
  if (!pane || (pane.cluster || focusedCluster) !== cluster) return false
  if (node.kind === 'view') return pane.view === node.view
  if (node.kind === 'type') return pane.view === 'resources' && sameGVR(pane.gvr, node.type.gvr)
  return false
}

const ITEM_FOCUS = 'outline-none focus-visible:ring-2 focus-visible:ring-ring/60 focus-visible:ring-inset'

function NavItem({ cluster, node, level }: { cluster: string; node: NavNode; level: number }) {
  const focus = useTreeFocus()
  const clusters = useClusterStore()
  const key = navKey(cluster, node.id)
  const folder = node.kind === 'folder'
  const open = usePanes((s) => folder && (s.navExpanded[cluster] ?? EMPTY).includes(node.id))
  // An unpinned pane follows the catalog's focused cluster.
  const focusedCluster = useStore(clusters, (s) => s.focusedCluster)
  const selected = usePanes((s) =>
    isSelected(
      s.panes.find((p) => p.id === s.focused),
      focusedCluster,
      cluster,
      node,
    ),
  )

  const setOpen = (v: boolean) => usePanes.getState().setNavExpanded(cluster, node.id, v)

  const activate = () => {
    if (node.kind === 'folder') {
      setOpen(!open)
      return
    }
    const { focused, update } = usePanes.getState()
    if (node.kind === 'view') update(focused, { cluster, view: node.view })
    else
      update(focused, {
        cluster,
        view: 'resources',
        gvr: node.type.gvr,
        selection: null,
      })
    clusters.getState().focus(cluster)
  }

  const onKeyDown = (e: KeyboardEvent<HTMLLIElement>) => {
    if (e.target !== e.currentTarget) return
    const el = e.currentTarget
    switch (e.key) {
      case 'ArrowRight':
        if (folder && !open) setOpen(true)
        else if (folder) firstChildTreeItem(el)?.focus()
        break
      case 'ArrowLeft':
        if (folder && open) setOpen(false)
        else parentTreeItem(el)?.focus()
        break
      case 'Enter':
      case ' ':
        activate()
        break
      default:
        // ↑/↓/Home/End belong to the catalog tree.
        return
    }
    e.preventDefault()
    e.stopPropagation()
  }

  const title =
    node.kind === 'type'
      ? `${node.type.kind} · ${node.type.gvr.resource}${node.type.gvr.group ? '.' + node.type.gvr.group : ''}/${node.type.gvr.version}`
      : undefined

  return (
    <li
      ref={focus.register(key)}
      role="treeitem"
      aria-level={level}
      aria-expanded={folder ? open : undefined}
      aria-selected={selected}
      aria-label={node.label}
      data-key={key}
      tabIndex={focus.tabStop === key ? 0 : -1}
      onFocus={(e) => e.target === e.currentTarget && focus.setActive(key)}
      onKeyDown={onKeyDown}
      className={ITEM_FOCUS}
    >
      <div
        onClick={activate}
        title={title}
        style={{ paddingLeft: (level - TOP_LEVEL) * 12 }}
        className={cn(
          'flex cursor-default items-center gap-1 rounded-sm py-0.5 pr-2 text-xs hover:bg-sidebar-accent',
          selected ? 'bg-sidebar-accent font-medium text-foreground' : 'text-sidebar-foreground',
        )}
      >
        {folder ? (
          <ChevronRight
            aria-hidden
            className={cn('size-3 shrink-0 text-muted-foreground transition-transform', open && 'rotate-90')}
          />
        ) : (
          <span aria-hidden className="size-3 shrink-0" />
        )}
        <span className="truncate">{node.label}</span>
        {folder && (
          <span aria-hidden className="ml-auto text-[10px] text-muted-foreground tabular-nums">
            {node.children.length}
          </span>
        )}
      </div>
      {folder && open && (
        <ul role="group" aria-label={node.label}>
          <NavItems cluster={cluster} nodes={node.children} level={level + 1} />
        </ul>
      )}
    </li>
  )
}
