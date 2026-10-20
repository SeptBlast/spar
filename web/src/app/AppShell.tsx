import { PanelBottom, PanelRight } from 'lucide-react'
import { useEffect, useState, type CSSProperties, type ReactNode } from 'react'
import { useStore } from 'zustand'
import { Button } from '@/components/ui/button'
import { ClusterRail } from '@/features/clusters/ClusterRail'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { HEALTH_DOT_CLASS, shortName, STATE_LABEL } from '@/features/clusters/health'
import { cn } from '@/lib/utils'

/** Wails v2 treats elements with this CSS variable as a window drag region. */
const dragRegion = { '--wails-draggable': 'drag' } as CSSProperties
const noDrag = { '--wails-draggable': 'no-drag' } as CSSProperties

/** Follows the OS light/dark preference. Task 22 adds the explicit switch. */
function useSystemTheme() {
  useEffect(() => {
    const mq = window.matchMedia('(prefers-color-scheme: dark)')
    const apply = () => document.documentElement.classList.toggle('dark', mq.matches)
    apply()
    mq.addEventListener('change', apply)
    return () => mq.removeEventListener('change', apply)
  }, [])
}

interface AppShellProps {
  clusters: ClusterStore
  /** False when running in a plain browser without the Wails backend. */
  desktop: boolean
}

/**
 * The window layout (spec §6): cluster rail | resource sidebar | workspace
 * (pane container) | detail panel, with the bottom dock under the workspace.
 * Only the rail is functional in Task 18; the rest are placeholders that the
 * following tasks fill (19 sidebar + panes, 20 detail, 21 dock).
 */
export function AppShell({ clusters, desktop }: AppShellProps) {
  useSystemTheme()
  const [detailOpen, setDetailOpen] = useState(true)
  const [dockOpen, setDockOpen] = useState(true)

  return (
    <div className="flex h-full flex-col">
      <header
        style={dragRegion}
        className="flex h-9 shrink-0 items-center border-b bg-rail pr-2 pl-20 text-xs text-muted-foreground"
      >
        <span className="font-semibold text-foreground">Spar</span>
        {!desktop && <span className="ml-3">browser preview — no backend</span>}
        <div className="ml-auto flex gap-1" style={noDrag}>
          <Button
            variant="ghost"
            size="icon"
            className="size-7"
            aria-label="Toggle bottom dock"
            aria-pressed={dockOpen}
            onClick={() => setDockOpen((v) => !v)}
          >
            <PanelBottom />
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="size-7"
            aria-label="Toggle detail panel"
            aria-pressed={detailOpen}
            onClick={() => setDetailOpen((v) => !v)}
          >
            <PanelRight />
          </Button>
        </div>
      </header>

      <div className="flex min-h-0 flex-1">
        <ClusterRail store={clusters} />

        <aside
          aria-label="Resources"
          data-region="sidebar"
          className="flex w-56 shrink-0 flex-col border-r bg-sidebar text-sidebar-foreground"
        >
          <Placeholder title="Resources">Resource types appear here once a cluster is connected.</Placeholder>
        </aside>

        <div className="flex min-w-0 flex-1 flex-col">
          <div className="flex min-h-0 flex-1">
            <main aria-label="Workspace" data-region="workspace" className="flex min-w-0 flex-1">
              <PaneContainer clusters={clusters} />
            </main>
            {detailOpen && (
              <aside
                aria-label="Details"
                data-region="detail"
                className="flex w-[360px] shrink-0 flex-col border-l bg-background"
              >
                <Placeholder title="Details">Select an object to see its overview, YAML and events.</Placeholder>
              </aside>
            )}
          </div>
          {dockOpen && (
            <section
              aria-label="Dock"
              data-region="dock"
              className="flex h-56 shrink-0 flex-col border-t bg-background"
            >
              <Placeholder title="Dock">Logs and terminals open here.</Placeholder>
            </section>
          )}
        </div>
      </div>
    </div>
  )
}

/**
 * The workspace pane container. Task 18 renders a single pane bound to the
 * focused cluster; Task 19 replaces this with state/panes.ts and Task 26
 * splits it into up to four panes. Every pane shows its cluster name and the
 * production accent (spec §6.2).
 */
function PaneContainer({ clusters }: { clusters: ClusterStore }) {
  const focusedId = useStore(clusters, (s) => s.focusedCluster)
  const info = useStore(clusters, (s) => s.clusters.find((c) => c.id === focusedId))
  const count = useStore(clusters, (s) => s.clusters.length)
  const loaded = useStore(clusters, (s) => s.loaded)
  const connectError = useStore(clusters, (s) => (focusedId ? s.connectErrors[focusedId] : undefined))

  return (
    <div className="flex min-w-0 flex-1 flex-col" data-pane-id="pane-1">
      <div
        className={cn(
          'flex h-9 shrink-0 items-center gap-2 border-b px-3 text-sm',
          info?.tags.production && 'border-t-2 border-t-production',
        )}
      >
        {info ? (
          <>
            <span aria-hidden className={cn('size-2 rounded-full', HEALTH_DOT_CLASS[info.state])} />
            <span className="truncate font-medium" title={info.name}>
              {shortName(info.name)}
            </span>
            <span className="text-xs text-muted-foreground">{STATE_LABEL[info.state]}</span>
            {info.tags.production && (
              <span className="rounded bg-production/15 px-1.5 text-xs font-medium text-production">production</span>
            )}
            {info.tags.readOnly && <span className="text-xs text-muted-foreground">read-only</span>}
          </>
        ) : (
          <span className="text-muted-foreground">No cluster selected</span>
        )}
      </div>
      <div className="flex flex-1 items-center justify-center p-6 text-center text-sm text-muted-foreground">
        {!loaded
          ? 'Loading kubeconfig contexts…'
          : connectError
            ? `Could not connect: ${connectError.message}`
            : info?.message
              ? info.message
              : info
                ? 'Pick a resource type from the sidebar.'
                : count > 0
                  ? `${count} contexts found. Click a cluster in the rail to connect.`
                  : 'No kubeconfig contexts found.'}
      </div>
    </div>
  )
}

function Placeholder({ title, children }: { title: string; children: ReactNode }) {
  return (
    <>
      <div className="flex h-9 shrink-0 items-center border-b px-3 text-xs font-semibold tracking-wide text-muted-foreground uppercase">
        {title}
      </div>
      <div className="p-3 text-xs text-muted-foreground">{children}</div>
    </>
  )
}
