import { RotateCw, ShieldAlert } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import '@xterm/xterm/css/xterm.css'
import { useDockStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import type { DockTab } from '@/features/dock/dockStore'
import { useEditorTheme } from '@/features/editor/theme'
import { webURL } from './links'
import { OpenLinkDialog } from './OpenLinkDialog'

const THEMES = {
  vs: { background: '#ffffff', foreground: '#1f2328', cursor: '#1f2328', selectionBackground: '#add6ff' },
  'vs-dark': { background: '#1e1e1e', foreground: '#d4d4d4', cursor: '#d4d4d4', selectionBackground: '#264f78' },
} as const

/** Resize events are debounced so a window drag sends one SessionResize. */
const RESIZE_DEBOUNCE_MS = 100

/**
 * TerminalPane is one shell tab of the dock (spec §6.7): xterm.js with the
 * fit addon, loaded on first use. It replays the tab's backlog, then
 * writes session-data as it arrives; keystrokes go to SessionInput and
 * size changes (debounced, never 0×0) to SessionResize. When the session
 * ends, the reason is written into the terminal. Links in the output (OSC 8)
 * are untrusted: only http(s) ones can be opened, after a confirmation.
 */
export function TerminalPane({ tab }: { tab: DockTab }) {
  const dock = useDockStore()
  const host = useRef<HTMLDivElement>(null)
  const term = useRef<import('@xterm/xterm').Terminal | null>(null)
  const theme = useEditorTheme()
  const transport = useTransport()
  const [link, setLink] = useState<string | null>(null)

  useEffect(() => {
    let disposed = false
    const cleanups: (() => void)[] = []
    void Promise.all([import('@xterm/xterm'), import('@xterm/addon-fit')]).then(([{ Terminal }, { FitAddon }]) => {
      if (disposed || !host.current) return
      const t = new Terminal({
        cursorBlink: true,
        fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
        fontSize: 12,
        theme: THEMES[document.documentElement.classList.contains('dark') ? 'vs-dark' : 'vs'],
        // Replaces xterm's confirm()+window.open default.
        linkHandler: { activate: (_event, uri) => setLink(webURL(uri)) },
      })
      const fit = new FitAddon()
      t.loadAddon(fit)
      t.open(host.current)
      term.current = t
      cleanups.push(() => t.dispose())

      const d = dock.getState()
      // Keystrokes are wired only after the backlog is parsed: xterm answers
      // query sequences in the replay through onData, and those answers must
      // not reach the remote shell as input. Live chunks queue behind it.
      let input: { dispose(): void } | undefined
      t.write(d.execBacklog(tab.id), () => {
        if (disposed) return
        input = t.onData((data) => dock.getState().input(tab.id, data))
      })
      cleanups.push(() => input?.dispose())
      cleanups.push(
        d.subscribeData(tab.id, (chunk) => {
          if (chunk === null) t.reset()
          else if (chunk.data) t.write(chunk.data)
        }),
      )

      const resize = () => {
        const el = host.current
        if (!el || el.clientWidth === 0 || el.clientHeight === 0) return
        fit.fit()
        dock.getState().resize(tab.id, t.cols, t.rows)
      }
      let timer: ReturnType<typeof setTimeout> | undefined
      const ro = new ResizeObserver(() => {
        clearTimeout(timer)
        timer = setTimeout(resize, RESIZE_DEBOUNCE_MS)
      })
      ro.observe(host.current)
      cleanups.push(() => {
        clearTimeout(timer)
        ro.disconnect()
      })
      resize()
    })
    return () => {
      disposed = true
      term.current = null
      for (const c of cleanups.reverse()) c()
    }
  }, [dock, tab.id])

  useEffect(() => {
    if (term.current) term.current.options.theme = THEMES[theme]
  }, [theme])

  // A new session (Reconnect) needs the current size; an ended one says why.
  useEffect(() => {
    const t = term.current
    if (!t) return
    if (tab.status === 'live') dock.getState().resize(tab.id, t.cols, t.rows)
    if (tab.status === 'ended') t.write(`\r\n[session ended${tab.error ? `: ${tab.error.message}` : ''}]\r\n`)
  }, [dock, tab.id, tab.status, tab.error])

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {tab.kind === 'nodeshell' && (
        <p role="note" className="flex items-center gap-1.5 border-b bg-status-error/10 px-2 py-1 text-xs font-medium text-status-error">
          <ShieldAlert aria-hidden className="size-3.5 shrink-0" />
          Privileged node shell on {tab.ref.name}: commands run as root on the host.
        </p>
      )}
      {(tab.status === 'ended' || tab.status === 'idle') && (
        <div className="flex items-center gap-2 border-b px-2 py-1 text-xs">
          <span
            role={tab.error ? 'alert' : 'status'}
            className={tab.error ? 'text-status-error' : 'text-muted-foreground'}
          >
            {tab.error ? tab.error.message : tab.status === 'idle' ? 'Not connected.' : 'Session ended.'}
          </span>
          {/* Reconnecting a debug tab would add another container to the pod. */}
          {tab.kind !== 'debug' && (
            <Button size="xs" variant="outline" onClick={() => void dock.getState().reconnect(tab.id)}>
              <RotateCw aria-hidden />
              Reconnect
            </Button>
          )}
        </div>
      )}
      <div ref={host} data-testid="terminal" className="min-h-0 flex-1 p-1" />
      {link && <OpenLinkDialog url={link} onOpen={() => transport.openURL(link)} onClose={() => setLink(null)} />}
    </div>
  )
}
