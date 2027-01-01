import { PanelBottom, PanelRight } from 'lucide-react'
import { lazy, Suspense, useState, type CSSProperties } from 'react'
import { useStore } from 'zustand'
import { useDockStore } from '@/app/spar'
import { usePaneHistoryKeys } from '@/app/usePaneHistoryKeys'
import { Workspace } from '@/app/Workspace'
import { Button } from '@/components/ui/button'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { WorkloadActionHost } from '@/features/actions/WorkloadActionHost'
import { ClusterTree } from '@/features/catalog/ClusterTree'
import { AskPane } from '@/features/ai/AskPane'
import { useAskDialog } from '@/features/ai/askStore'
import { CloudDialog } from '@/features/cloud/CloudDialog'
import { useCloudDialog } from '@/features/cloud/cloudStore'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { DebugPanel } from '@/features/debug/DebugPanel'
import { CrashBanner } from '@/features/diagnostics/CrashBanner'
import { DetailPanel } from '@/features/details/DetailPanel'
import { Dock } from '@/features/dock/Dock'
import { useHelm } from '@/features/helm/helmStore'
import { useKeymap } from '@/features/keyboard/useKeymap'
import { Splitter } from '@/features/layout/Splitter'
import { useRefreshNav } from '@/features/nav/discovery'
import { NavTree } from '@/features/nav/NavTree'
import { usePanesFollowCatalog, usePanesReleaseDisconnected } from '@/features/nav/usePanesFollowCatalog'
import { CommandPalette } from '@/features/palette/CommandPalette'
import { LeftoverShellBanner } from '@/features/shells/LeftoverShellBanner'
import { ConfigErrorBanner } from '@/features/settings/ConfigErrorNotice'
import { ConfigWarningsNotice } from '@/features/settings/ConfigWarningsNotice'
import { SettingsDialog } from '@/features/settings/SettingsDialog'
import { useSettingsDialog } from '@/features/settings/settingsDialogStore'
import { CompareDialog } from '@/features/compare/CompareDialog'
import { ObjectDiff } from '@/features/compare/ObjectDiff'
import type { GVR, ObjectRef } from '@/transport/types'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { useApplyTheme } from '@/features/theme/theme'
import { UpdateNotice } from '@/features/updates/UpdateNotice'
import { useUpdateChecks } from '@/features/updates/useUpdateChecks'
import { cn } from '@/lib/utils'
import { DETAIL_MAX_WIDTH, DETAIL_MIN_WIDTH, usePanes } from '@/state/panes'

// Helm dialogs use Monaco: loaded when one is first opened.
const HelmActionHost = lazy(() => import('@/features/helm/HelmActionHost'))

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
  const settings = useSettingsDialog()
  const openSettings = (file?: string) => settings.show({ file })
  // Compare dialogs (Task 26) act on the focused pane as it was when opened.
  const [comparing, setComparing] = useState<{ paneId: string; gvr: GVR; cluster: string } | null>(null)
  const [diffing, setDiffing] = useState<ObjectRef | null>(null)
  const openCompare = () => {
    const s = usePanes.getState()
    const p = s.panes.find((x) => x.id === s.focused)
    const cluster = p?.cluster || clusters.getState().focusedCluster
    if (p?.gvr && cluster) setComparing({ paneId: p.id, gvr: p.gvr, cluster })
  }
  const openCompareWith = () => {
    const s = usePanes.getState()
    const sel = s.panes.find((x) => x.id === s.focused)?.selection
    if (sel) setDiffing(sel)
  }
  const toggleDebug = () => setDebugOpen((v) => !v)
  useKeymap({
    onPalette: () => setPaletteOpen((v) => !v),
    onDebug: toggleDebug,
    onSettings: () => openSettings(),
  })
  const detailOpen = usePanes((s) => s.detailOpen)
  const detailWidth = usePanes((s) => s.detailWidth)
  // The detail panel only appears once an object is selected in the focused pane.
  const hasSelection = usePanes((s) => !!s.panes.find((p) => p.id === s.focused)?.selection)
  const showDetail = detailOpen && hasSelection
  const { setDetailOpen, setDetailWidth } = usePanes.getState()
  const dock = useDockStore()
  const dockOpen = useStore(dock, (s) => s.open)
  const focusedPane = usePanes((s) => s.focused)
  const { production } = useClusterGuards(usePaneCluster(focusedPane))
  usePanesFollowCatalog(clusters)
  usePanesReleaseDisconnected(clusters)
  usePaneHistoryKeys()
  useUpdateChecks()
  const refreshNav = useRefreshNav()
  const helmDialog = useHelm((s) => !!s.request)
  const cloudOpen = useCloudDialog((s) => s.open)
  const askOpen = useAskDialog((s) => s.open)

  return (
    <div
      data-testid="app-shell"
      data-production={production || undefined}
      className={cn('flex h-full flex-col', production && 'border-2 border-production')}
    >
      {/* Matches the native 28px title band in px (cmd/spar: TitleBarHidden), so
          the text-size setting (rem) never pulls it out of line with the traffic
          lights. The title is centred like a native macOS window title. */}
      <header
        style={{ ...dragRegion, height: 28, fontSize: 12 }}
        // The webview covers the hidden native title bar, so macOS never sees
        // this double-click: zoom like a native title bar (not on buttons).
        onDoubleClick={(e) => {
          if ((e.target as Element).closest('button, a, input')) return
          ;(window as { runtime?: { WindowToggleMaximise?(): void } }).runtime?.WindowToggleMaximise?.()
        }}
        className="relative flex shrink-0 items-center border-b bg-rail pr-1.5 pl-[78px] text-muted-foreground"
      >
        <span className="pointer-events-none absolute inset-x-0 flex items-center justify-center gap-1.5">
          <img src="./favicon.svg" alt="" aria-hidden style={{ width: 14, height: 14 }} />
          <span className="font-semibold text-foreground" style={{ fontSize: 13 }}>
            Spar
          </span>
          {!desktop && <span>— browser preview, no backend</span>}
        </span>
        <div className="relative ml-auto flex gap-0.5" style={noDrag}>
          <Button
            variant="ghost"
            size="icon"
            style={{ width: 22, height: 22 }}
            aria-label="Toggle bottom dock"
            title="Dock (⌘J)"
            aria-pressed={dockOpen}
            onClick={() => dock.getState().toggle()}
          >
            <PanelBottom style={{ width: 14, height: 14 }} />
          </Button>
          <Button
            variant="ghost"
            size="icon"
            style={{ width: 22, height: 22 }}
            aria-label="Toggle detail panel"
            aria-pressed={showDetail}
            disabled={!hasSelection}
            title={hasSelection ? 'Details' : 'Select an object to see its details'}
            onClick={() => setDetailOpen(!detailOpen)}
          >
            <PanelRight style={{ width: 14, height: 14 }} />
          </Button>
        </div>
      </header>
      <ConfigErrorBanner />
      <LeftoverShellBanner />
      <CrashBanner />
      <ConfigWarningsNotice />
      <UpdateNotice />

      <div className="flex min-h-0 flex-1">
        <ClusterTree store={clusters} renderNav={renderNav} onRefreshNav={refreshNav} onOpenSettings={openSettings} />

        <div className="flex min-w-0 flex-1 flex-col">
          <div className="flex min-h-0 flex-1">
            <main aria-label="Workspace" data-region="workspace" className="flex min-w-0 flex-1">
              <Workspace />
            </main>
            {hasSelection && (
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
            )}
            {showDetail && (
              <aside
                aria-label="Details"
                data-region="detail"
                className="flex shrink-0 flex-col bg-background"
                // The stored width may outgrow a smaller window; the workspace keeps room.
                style={{ width: detailWidth, maxWidth: '60%' }}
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
        onOpenSettings={() => openSettings()}
        onCompare={openCompare}
        onCompareWith={openCompareWith}
      />
      {settings.open && (
        <SettingsDialog
          open
          onOpenChange={(open) => !open && settings.close()}
          initialFile={settings.file}
          initialTab={settings.tab}
          initialCluster={settings.cluster}
        />
      )}
      <WorkloadActionHost />
      {askOpen && <AskPane onClose={() => useAskDialog.getState().setOpen(false)} />}
      {cloudOpen && <CloudDialog onClose={() => useCloudDialog.getState().setOpen(false)} />}
      {helmDialog && (
        <Suspense fallback={null}>
          <HelmActionHost />
        </Suspense>
      )}
      {comparing && (
        <CompareDialog
          paneId={comparing.paneId}
          gvr={comparing.gvr}
          kind={comparing.gvr.resource}
          cluster={comparing.cluster}
          onOpenChange={(o) => !o && setComparing(null)}
        />
      )}
      {diffing && <ObjectDiff left={diffing} onOpenChange={(o) => !o && setDiffing(null)} />}
      {debugOpen && <DebugPanel onClose={() => setDebugOpen(false)} />}
    </div>
  )
}

const renderNav = (clusterId: string) => <NavTree clusterId={clusterId} />
