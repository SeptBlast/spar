import { useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { toSparError } from '@/transport/transport'
import type { GVR } from '@/transport/types'
import { startCompare } from './useCompare'

/**
 * CompareDialog picks the live clusters to show one resource type across
 * (spec §4.10). startCompare merges them into the pane when their columns
 * match, else opens linked panes side by side.
 */
export function CompareDialog({
  paneId,
  gvr,
  kind,
  cluster,
  onOpenChange,
}: {
  paneId: string
  gvr: GVR
  kind: string
  /** The pane's own cluster: always included. */
  cluster: string
  onOpenChange(open: boolean): void
}) {
  const t = useTransport()
  const store = useClusterStore()
  const live = useStore(store, (s) => s.liveClusters)
  const infos = useStore(store, (s) => s.clusters)
  const options = [cluster, ...live.filter((id) => id !== cluster)]
  const [picked, setPicked] = useState<string[]>(options)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const name = (id: string) => infos.find((c) => c.id === id)?.name ?? id

  const run = async () => {
    setBusy(true)
    try {
      await startCompare(t, { paneId, gvr, clusters: options.filter((id) => picked.includes(id)) })
      onOpenChange(false)
    } catch (e) {
      setError(toSparError(e).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Compare {kind} across clusters</DialogTitle>
          <DialogDescription>
            Same columns: one merged table with a Cluster column. Otherwise: linked panes side by side (up to four).
          </DialogDescription>
        </DialogHeader>
        {options.length < 2 && (
          <p className="text-xs text-muted-foreground">Make another cluster live (⌘-click it in the catalog) to compare.</p>
        )}
        <ul className="grid gap-1 text-xs">
          {options.map((id) => (
            <li key={id}>
              <label className="inline-flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={picked.includes(id)}
                  disabled={id === cluster}
                  onChange={(e) => setPicked((p) => (e.target.checked ? [...p, id] : p.filter((x) => x !== id)))}
                />
                {name(id)}
              </label>
            </li>
          ))}
        </ul>
        {error && (
          <p role="alert" className="text-xs text-status-error">
            {error}
          </p>
        )}
        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button disabled={busy || picked.length < 2} onClick={() => void run()}>
            Compare
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
