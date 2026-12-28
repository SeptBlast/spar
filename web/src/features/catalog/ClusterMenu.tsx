import { Columns2, Copy, FileCode, Link2, Pin, PinOff, Plug, Unplug } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useStore } from 'zustand'
import { ContextMenu } from 'radix-ui'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { confirmLeave } from '@/features/editor/leaveGuard'
import { usePanes } from '@/state/panes'
import { isCancelled, toSparError } from '@/transport/transport'
import type { ClusterInfo } from '@/transport/types'

const ITEM =
  'flex cursor-default items-center gap-2 rounded-sm px-2 py-1 text-xs outline-none select-none data-[disabled]:opacity-50 data-[highlighted]:bg-accent data-[highlighted]:text-accent-foreground'

/**
 * ClusterMenu is a catalog row's right-click menu: connect or disconnect,
 * open in a new pane, pin, the production and read-only tags, copy the
 * context name or server, and edit the kubeconfig the context comes from.
 * Tag changes go through SetClusterTags; the backend's cluster-state event
 * updates the row.
 */
export function ClusterMenu({
  info,
  store,
  onOpenSettings,
  children,
}: {
  info: ClusterInfo
  store: ClusterStore
  onOpenSettings?: (file?: string) => void
  children: ReactNode
}) {
  const live = useStore(store, (s) => s.liveClusters.includes(info.id))
  const pinned = useStore(store, (s) => s.hotbar.includes(info.id))
  const s = store.getState()
  const [tagError, setTagError] = useState<string | null>(null)
  const setTags = (patch: Partial<ClusterInfo['tags']>) =>
    void s.setTags(info.id, { ...info.tags, ...patch }).catch((e: unknown) => {
      // A declined confirmation changed nothing: say nothing.
      if (!isCancelled(e)) setTagError(toSparError(e).message)
    })
  const copy = (text: string) => void navigator.clipboard?.writeText(text).catch(() => {})
  // Splitting moves the detail panel to the new pane: ask first if it is dirty.
  const openInPane = () =>
    confirmLeave(() => {
      const p = usePanes.getState()
      if (p.split(p.focused, 'h'))
        usePanes.getState().update(usePanes.getState().focused, { cluster: info.id, view: 'overview', selection: null })
      if (!live) void s.connect(info.id, { focus: false })
    })

  return (
    <ContextMenu.Root>
      <ContextMenu.Trigger asChild>{children}</ContextMenu.Trigger>
      <ContextMenu.Portal>
        {/* React bubbles portal events through the component tree: without
            this, choosing an item would also click (activate) the row. */}
        <ContextMenu.Content
          onClick={(e) => e.stopPropagation()}
          onKeyDown={(e) => e.stopPropagation()}
          aria-label={`${info.name} actions`}
          className="z-50 min-w-48 rounded-md border bg-popover p-1 text-popover-foreground shadow-md"
        >
          {live ? (
            <ContextMenu.Item className={ITEM} onSelect={() => void s.disconnect(info.id)}>
              <Unplug aria-hidden className="size-3.5" />
              Disconnect
            </ContextMenu.Item>
          ) : (
            <ContextMenu.Item className={ITEM} onSelect={() => void s.connect(info.id, { focus: false })}>
              <Plug aria-hidden className="size-3.5" />
              Connect
            </ContextMenu.Item>
          )}
          <ContextMenu.Item className={ITEM} onSelect={openInPane}>
            <Columns2 aria-hidden className="size-3.5" />
            Open in new pane
          </ContextMenu.Item>
          <ContextMenu.Item className={ITEM} onSelect={() => void (pinned ? s.unpin(info.id) : s.pin(info.id))}>
            {pinned ? <PinOff aria-hidden className="size-3.5" /> : <Pin aria-hidden className="size-3.5" />}
            {pinned ? 'Unpin from hotbar' : 'Pin to hotbar'}
          </ContextMenu.Item>
          <ContextMenu.Separator className="my-1 h-px bg-border" />
          <ContextMenu.CheckboxItem
            className={ITEM}
            checked={info.tags.production}
            onCheckedChange={(v) => setTags({ production: v })}
          >
            <span aria-hidden className="w-3.5 text-center">
              {info.tags.production ? '✓' : ''}
            </span>
            Production
          </ContextMenu.CheckboxItem>
          <ContextMenu.CheckboxItem
            className={ITEM}
            checked={info.tags.readOnly}
            onCheckedChange={(v) => setTags({ readOnly: v })}
          >
            <span aria-hidden className="w-3.5 text-center">
              {info.tags.readOnly ? '✓' : ''}
            </span>
            Read-only
          </ContextMenu.CheckboxItem>
          <ContextMenu.Separator className="my-1 h-px bg-border" />
          <ContextMenu.Item className={ITEM} onSelect={() => copy(info.name)}>
            <Copy aria-hidden className="size-3.5" />
            Copy context name
          </ContextMenu.Item>
          {info.server && (
            <ContextMenu.Item className={ITEM} onSelect={() => copy(info.server)}>
              <Link2 aria-hidden className="size-3.5" />
              Copy server URL
            </ContextMenu.Item>
          )}
          {onOpenSettings && (
            <ContextMenu.Item className={ITEM} onSelect={() => onOpenSettings(info.file)}>
              <FileCode aria-hidden className="size-3.5" />
              Edit kubeconfig…
            </ContextMenu.Item>
          )}
        </ContextMenu.Content>
      </ContextMenu.Portal>
      {tagError !== null && (
        // Portal events bubble through React: don't let them activate the row.
        <span className="contents" onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
          <Dialog open onOpenChange={(o) => !o && setTagError(null)}>
            <DialogContent className="sm:max-w-md">
              <DialogHeader>
                <DialogTitle>Could not change the tags of {info.name}</DialogTitle>
                <DialogDescription role="alert">{tagError}</DialogDescription>
              </DialogHeader>
              <DialogFooter>
                <Button onClick={() => setTagError(null)}>OK</Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        </span>
      )}
    </ContextMenu.Root>
  )
}
