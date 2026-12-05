import { PanelBottom, PanelRight } from 'lucide-react'
import { useState, type CSSProperties } from 'react'
import { useStore } from 'zustand'
import { useDockStore } from '@/app/spar'
import { usePaneHistoryKeys } from '@/app/usePaneHistoryKeys'
import { Workspace } from '@/app/Workspace'
import { Button } from '@/components/ui/button'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { ClusterTree } from '@/features/catalog/ClusterTree'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { DebugPanel } from '@/features/debug/DebugPanel'
import { DetailPanel } from '@/features/details/DetailPanel'
import { Dock } from '@/features/dock/Dock'
import { useKeymap } from '@/features/keyboard/useKeymap'
import { Splitter } from '@/features/layout/Splitter'
import { useRefreshNav } from '@/features/nav/discovery'
import { NavTree } from '@/features/nav/NavTree'
import { usePanesFollowCatalog, usePaneTypeGuard } from '@/features/nav/usePanesFollowCatalog'
import { CommandPalette } from '@/features/palette/CommandPalette'
import { SettingsDialog } from '@/features/settings/SettingsDialog'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { useApplyTheme } from '@/features/theme/theme'
import { cn } from '@/lib/utils'
import { DETAIL_MAX_WIDTH, DETAIL_MIN_WIDTH, usePanes } from '@/state/panes'

/** Wails v2 treats elements with this CSS variable as a window drag region. */
const dragRegion = { '--wails-draggable': 'drag' } as CSSProperties
const noDrag = { '--wails-draggable': 'no-drag' } as CSSProperties

interface AppShellProps {
  clusters: ClusterStore
  /** False when running in a plain browser without the Wails backend. */
  desktop: boolean
}

/**
 * The window layout (spec §6, §6.3, §6.4): cluster catalog tree (with each
 * expanded cluster's navigation tree) | workspace (pane container) | detail
 * panel, with the bottom dock under the workspace. The detail panel follows
 * the focused pane (state/panes.ts); its width and the dock height are
 * set with splitters and kept in the stores for Task 22 to persist.
 * The dock (logs and shells) is toggled with ⌘J. A production cluster in the
 * focused pane puts a red accent border on the shell. Components below
 * reach the transport and cluster store through SparProvider. ⌘K opens
 * the command palette, ⌘, Settings and ⌘⇧D the debug panel (useKeymap).
 */
export function AppShell({ clusters, desktop }: AppShellProps) {
  useApplyTheme()
  const [paletteOpen, setPaletteOpen] = useState(false)
  const [debugOpen, setDebugOpen] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(false)
  const toggleDebug = () => setDebugOpen((v) => !v)
  useKeymap({ onPalette: () => setPaletteOpen((v) => !v), onDebug: toggleDebug, onSettings: () => setSettingsOpen(true) })
  const detailOpen = usePanes((s) => s.detailOpen)
  const detailWidth = usePanes((s) => s.detailWidth)
  const { setDetailOpen, setDetailWidth } = usePanes.getState()
  const dock = useDockStore()
  const dockOpen = useStore(dock, (s) => s.open)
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
        <img src="./favicon.svg" alt="" aria-hidden className="mr-1.5 size-4" />
        <span className="font-semibold text-foreground">Spar</span>
        {!desktop && <span className="ml-3">browser preview — no backend</span>}
        <div className="ml-auto flex gap-1" style={noDrag}>
          <Button
            variant="ghost"
            size="icon"
            className="size-7"
            aria-label="Toggle bottom dock"
            aria-pressed={dockOpen}
            onClick={() => dock.getState().toggle()}
          >
            <PanelBottom />
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="size-7"
            aria-label="Toggle detail panel"
            aria-pressed={detailOpen}
            onClick={() => setDetailOpen(!detailOpen)}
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
            <Splitter
              label="Resize details"
              orientation="vertical"
              reverse
              min={DETAIL_MIN_WIDTH}
              max={DETAIL_MAX_WIDTH}
              value={detailWidth}
              onChange={setDetailWidth}
              onCollapse={() => setDetailOpen(!detailOpen)}
              className="border-l"
            />
            {detailOpen && (
              <aside
                aria-label="Details"
                data-region="detail"
                className="flex shrink-0 flex-col bg-background"
                style={{ width: detailWidth }}
              >
                <DetailPanel paneId={focusedPane} />
              </aside>
            )}
          </div>
          <Dock />
        </div>
      </div>
      <CommandPalette
        open={paletteOpen}
        onOpenChange={setPaletteOpen}
        onToggleDebug={toggleDebug}
        onOpenSettings={() => setSettingsOpen(true)}
      />
      {settingsOpen && <SettingsDialog open onOpenChange={setSettingsOpen} />}
      {debugOpen && <DebugPanel onClose={() => setDebugOpen(false)} />}
    </div>
  )
}

const renderNav = (clusterId: string) => <NavTree clusterId={clusterId} />
