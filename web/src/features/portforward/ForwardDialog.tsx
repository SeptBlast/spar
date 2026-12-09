import { useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { toSparError } from '@/transport/transport'
import type { PortForwardRequest } from '@/transport/types'
import { usePortForwards } from './portForwardStore'

/** openLocal opens http://127.0.0.1:<port> in the system browser (desktop) or a new tab. */
export function openLocal(port: number) {
  const url = `http://127.0.0.1:${port}`
  const rt = (window as { runtime?: { BrowserOpenURL?(u: string): void } }).runtime
  if (rt?.BrowserOpenURL) rt.BrowserOpenURL(url)
  else window.open(url, '_blank', 'noopener')
}

/**
 * ForwardDialog starts a port forward to a pod or Service port: the local
 * port (empty picks a free one) on 127.0.0.1, optionally opening it in the
 * browser once ready.
 */
export function ForwardDialog({ target, onOpenChange }: { target: Omit<PortForwardRequest, 'localPort'>; onOpenChange(open: boolean): void }) {
  const t = useTransport()
  const open = usePortForwards((s) => s.open)
  const [local, setLocal] = useState(target.port >= 1024 ? String(target.port) : '')
  const [browse, setBrowse] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const localPort = local.trim() === '' ? 0 : Number(local)
  const valid = Number.isInteger(localPort) && localPort >= 0 && localPort <= 65535

  const start = async () => {
    setBusy(true)
    setError(null)
    try {
      const f = await open(t, { ...target, localPort })
      if (browse) openLocal(f.localPort)
      onOpenChange(false)
    } catch (e) {
      setError(toSparError(e).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Port forward</DialogTitle>
          <DialogDescription>
            {target.kind === 'service' ? 'Service' : 'Pod'} {target.namespace}/{target.name} port {target.port}, on 127.0.0.1 only.
          </DialogDescription>
        </DialogHeader>
        <form
          className="grid gap-3 text-xs"
          onSubmit={(e) => {
            e.preventDefault()
            if (valid) void start()
          }}
        >
          <label className="grid gap-1">
            <span>Local port (empty: any free port)</span>
            <input
              aria-label="Local port"
              inputMode="numeric"
              autoFocus
              value={local}
              onChange={(e) => setLocal(e.target.value.replace(/[^0-9]/g, ''))}
              className="h-7 rounded border border-input bg-transparent px-2 font-mono outline-none focus-visible:border-ring"
            />
          </label>
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={browse} onChange={(e) => setBrowse(e.target.checked)} />
            Open in browser
          </label>
          {error && (
            <p role="alert" className="text-status-error">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={!valid || busy}>
              {busy ? 'Starting…' : 'Start'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
