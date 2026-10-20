import { PanelBottom, PanelRight } from 'lucide-react'
import { useEffect, useState, type CSSProperties, type ReactNode } from 'react'
import { usePaneHistoryKeys } from '@/app/usePaneHistoryKeys'
import { Workspace } from '@/app/Workspace'
import { Button } from '@/components/ui/button'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { ClusterTree } from '@/features/catalog/ClusterTree'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { DetailPanel } from '@/features/details/DetailPanel'
import { useRefreshNav } from '@/features/nav/discovery'
import { NavTree } from '@/features/nav/NavTree'
import { usePanesFollowCatalog, usePaneTypeGuard } from '@/features/nav/usePanesFollowCatalog'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { cn } from '@/lib/utils'
import { usePanes } from '@/state/panes'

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
 * The window layout (spec §6, §6.3, §6.4): cluster catalog tree (with each
 * expanded cluster's navigation tree) | workspace (pane container) | detail
 * panel, with the bottom dock under the workspace. The detail panel follows
 * the focused pane (state/panes.ts).
 * The dock is a placeholder that Task 21 fills. A production cluster in the
 * focused pane puts a red accent border on the shell. Components below
 * reach the transport and cluster store through SparProvider.
 */
export function AppShell({ clusters, desktop }: AppShellProps) {
  useSystemTheme()
  const [detailOpen, setDetailOpen] = useState(true)
  const [dockOpen, setDockOpen] = useState(true)
  const focusedPane = usePanes((s) => s.focused)
  const { production } = useClusterGuards(usePaneCluster(focusedPane))
  usePanesFollowCatalog(clusters)
  usePaneTypeGuard(focusedPane)
  usePaneHistoryKeys()
  const refreshNav = useRefreshNav()

  return (
    <div
      data-testid="app-shell"
      data-production={production || undefined}
      className={cn('flex h-full flex-col', production && 'border-2 border-production')}
    >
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
        <ClusterTree store={clusters} renderNav={renderNav} onRefreshNav={refreshNav} />

        <div className="flex min-w-0 flex-1 flex-col">
          <div className="flex min-h-0 flex-1">
            <main aria-label="Workspace" data-region="workspace" className="flex min-w-0 flex-1">
              <Workspace />
            </main>
            {detailOpen && (
              <aside
                aria-label="Details"
                data-region="detail"
                className="flex w-[360px] shrink-0 flex-col border-l bg-background"
              >
                <DetailPanel paneId={focusedPane} />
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

const renderNav = (clusterId: string) => <NavTree clusterId={clusterId} />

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
