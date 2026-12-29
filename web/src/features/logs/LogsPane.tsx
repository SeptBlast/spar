import { useVirtualizer } from '@tanstack/react-virtual'
import { ArrowDown, Download, RotateCw } from 'lucide-react'
import { useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from 'react'
import { useDockStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import type { DockState, DockTab } from '@/features/dock/dockStore'
import { cn } from '@/lib/utils'
import { toSparError } from '@/transport/transport'
import { compileSearch, type LogMatcher } from './logSearch'
import type { RingBuffer } from './ringBuffer'
import { SourceDot } from './SourceDot'
import { SourceLegend } from './SourceLegend'

const LINE_HEIGHT = 18
/** History choices (spec §5.1); 0 means no limit. */
const TAIL_OPTIONS = [100, 1000, 10000, 0]
const SINCE_OPTIONS = [
  { seconds: 0, label: 'Any time' },
  { seconds: 300, label: 'Last 5 minutes' },
  { seconds: 3600, label: 'Last hour' },
  { seconds: 86400, label: 'Last 24 hours' },
]
/** Pixels from the bottom that still count as "at the latest line". */
const BOTTOM_SLACK = 24

const NONE_HIDDEN: ReadonlySet<string> = new Set()

/**
 * MatchIndex keeps the sequence numbers of matching lines. It is extended
 * incrementally as lines arrive and rebuilt only when the query or the
 * buffer (a restarted stream) changes; evicted lines drop off the front.
 */
interface MatchIndex {
  buffer: RingBuffer<string> | null
  key: string | null
  next: number
  seqs: number[]
}

/** `key` names the test: a new one rebuilds the index; null indexes nothing. */
function updateIndex(ix: MatchIndex, buffer: RingBuffer<string>, key: string | null, test: (seq: number) => boolean) {
  if (ix.buffer !== buffer || ix.key !== key) {
    ix.buffer = buffer
    ix.key = key
    ix.next = buffer.firstSeq
    ix.seqs = []
  }
  if (key === null) return
  for (let s = Math.max(ix.next, buffer.firstSeq); s < buffer.nextSeq; s++) {
    if (test(s)) ix.seqs.push(s)
  }
  ix.next = buffer.nextSeq
  let drop = 0
  while (drop < ix.seqs.length && ix.seqs[drop] < buffer.firstSeq) drop++
  if (drop) ix.seqs.splice(0, drop)
}

function Toggle({ label, checked, onChange }: { label: string; checked: boolean; onChange(v: boolean): void }) {
  return (
    <label className="inline-flex items-center gap-1 select-none">
      <input type="checkbox" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      {label}
    </label>
  )
}

function Highlighted({ text, matcher }: { text: string; matcher: LogMatcher | null }) {
  if (!matcher) return text
  return matcher.split(text).map((p, i) =>
    p.match ? (
      <mark key={i} className="rounded-sm bg-yellow-300/70 text-inherit dark:bg-yellow-500/40">
        {p.text}
      </mark>
    ) : (
      p.text
    ),
  )
}

/**
 * LogsPane is one log tab of the dock (spec §6.7): a virtualised view over
 * the tab's RingBuffer with a toolbar (container, follow, previous,
 * timestamps, wrap, search with regex and matching-only, download). Log
 * text is always rendered as React text, never as HTML. Scrolling up
 * pauses follow; "Jump to latest" resumes it. A multi-pod tab prefixes each
 * line with its source, marked by the source's colour, and filters by source.
 */
export function LogsPane({ tab }: { tab: DockTab }) {
  const dock = useDockStore()
  const transport = useTransport()
  const [saveError, setSaveError] = useState<string | null>(null)
  const [version, bump] = useReducer((n: number) => n + 1, 0)
  const [follow, setFollow] = useState(true)
  const [wrap, setWrap] = useState(false)
  const [query, setQuery] = useState('')
  const [regex, setRegex] = useState(false)
  const [matchingOnly, setMatchingOnly] = useState(true)
  const scrollRef = useRef<HTMLDivElement>(null)
  const ix = useRef<MatchIndex>({ buffer: null, key: null, next: 0, seqs: [] })
  const view = useRef<MatchIndex>({ buffer: null, key: null, next: 0, seqs: [] })
  const [hidden, setHidden] = useState<ReadonlySet<string>>(NONE_HIDDEN)
  const multi = tab.kind === 'multilogs'

  useEffect(() => dock.getState().subscribeData(tab.id, bump), [dock, tab.id])

  const { matcher, error: searchError } = useMemo(() => compileSearch(query, regex), [query, regex])
  const buffer = dock.getState().logs(tab.id)
  // The source buffer moves in step with the lines: same sequence numbers.
  const sourceBuffer = multi ? dock.getState().logSources(tab.id) : null
  const sourceAt = (seq: number) => sourceBuffer?.atSeq(seq) ?? ''
  const shown = (seq: number) => !hidden.size || !hidden.has(sourceAt(seq))
  const hiddenKey = [...hidden].join(' ')
  updateIndex(ix.current, buffer, matcher && `${matcher.key} ${hiddenKey}`, (s) => shown(s) && matcher!.test(buffer.atSeq(s)!))
  // Hiding sources without "matching only" needs its own index of visible lines.
  const matching = matcher !== null && matchingOnly
  updateIndex(view.current, buffer, !matching && hidden.size ? hiddenKey : null, shown)
  const index = matching ? ix.current : hidden.size ? view.current : null
  const count = index ? index.seqs.length : buffer.length
  const seqAt = (i: number) => (index ? index.seqs[i] : buffer.firstSeq + i)
  const toggleSource = (source: string) =>
    setHidden((h) => {
      const next = new Set(h)
      if (!next.delete(source)) next.add(source)
      return next
    })

  const virtualizer = useVirtualizer({
    count,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => LINE_HEIGHT,
    overscan: 20,
  })

  // Follow: keep the latest line in view as lines arrive.
  useEffect(() => {
    if (follow && count > 0) virtualizer.scrollToIndex(count - 1, { align: 'end' })
  }, [follow, count, version, virtualizer])

  // Row heights vary only when lines wrap; re-measure on toggle.
  useEffect(() => {
    virtualizer.measure()
  }, [wrap, virtualizer])

  const onScroll = () => {
    const el = scrollRef.current
    if (el) setFollow(el.scrollHeight - el.scrollTop - el.clientHeight <= BOTTOM_SLACK)
  }

  const jump = () => {
    setFollow(true)
    const el = scrollRef.current
    if (el) el.scrollTop = el.scrollHeight
  }

  const download = async () => {
    setSaveError(null)
    let lines = buffer.toArray()
    if (multi) lines = lines.map((l, i) => `[${sourceAt(buffer.firstSeq + i)}] ${l}`)
    const name = multi ? `${tab.multi?.name || 'selector'}-all-pods.log` : `${tab.ref.name}-${tab.container}.log`
    try {
      // Resolves false when the user cancels: nothing to report.
      await transport.saveTextFile(name, lines.length ? `${lines.join('\n')}\n` : '')
    } catch (e) {
      setSaveError(toSparError(e).message)
    }
  }

  const restart = (p: Parameters<DockState['restartLogs']>[1]) => {
    setFollow(true)
    void dock.getState().restartLogs(tab.id, p)
  }

  const reconnect = (
    <Button size="xs" variant="outline" onClick={() => void dock.getState().reconnect(tab.id)}>
      <RotateCw aria-hidden />
      Reconnect
    </Button>
  )
  let banner: ReactNode = null
  if (tab.error) {
    banner = (
      <div className="flex items-center gap-2 border-b px-2 py-1 text-xs">
        <span role="alert" className="text-status-error">
          {tab.error.message}
        </span>
        {reconnect}
      </div>
    )
  } else if (tab.status === 'idle' || tab.status === 'ended') {
    banner = (
      <div role="status" className="flex items-center gap-2 border-b px-2 py-1 text-xs text-muted-foreground">
        {tab.status === 'idle' ? 'Not streaming.' : 'Stream ended.'}
        {reconnect}
      </div>
    )
  }

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      <div
        role="toolbar"
        aria-label="Log options"
        className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b px-2 py-1 text-xs"
      >
        <select
          aria-label="Container"
          className="rounded border bg-background px-1 py-0.5"
          value={tab.container}
          onChange={(e) => restart({ container: e.target.value })}
        >
          {multi && <option value="">All containers</option>}
          {tab.containers.map((c) => (
            <option key={c.name} value={c.name}>
              {c.kind === 'main' ? c.name : `${c.name} (${c.kind})`}
            </option>
          ))}
        </select>
        <label className="inline-flex items-center gap-1">
          Tail
          <select
            aria-label="Tail lines"
            className="rounded border bg-background px-1 py-0.5"
            value={tab.tailLines}
            onChange={(e) => restart({ tailLines: Number(e.target.value) })}
          >
            {TAIL_OPTIONS.map((n) => (
              <option key={n} value={n}>
                {n === 0 ? 'All' : n}
              </option>
            ))}
          </select>
        </label>
        <select
          aria-label="Since"
          className="rounded border bg-background px-1 py-0.5"
          value={tab.sinceSeconds}
          onChange={(e) => restart({ sinceSeconds: Number(e.target.value) })}
        >
          {SINCE_OPTIONS.map((o) => (
            <option key={o.seconds} value={o.seconds}>
              {o.label}
            </option>
          ))}
        </select>
        <Toggle label="Follow" checked={follow} onChange={(v) => (v ? jump() : setFollow(false))} />
        {!multi && <Toggle label="Previous" checked={tab.previous} onChange={(v) => restart({ previous: v })} />}
        <Toggle label="Timestamps" checked={tab.timestamps} onChange={(v) => restart({ timestamps: v })} />
        <Toggle label="Wrap" checked={wrap} onChange={setWrap} />
        <input
          type="search"
          aria-label="Search logs"
          placeholder="Search"
          className="w-40 rounded border bg-background px-1 py-0.5"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <Toggle label="Regex" checked={regex} onChange={setRegex} />
        <Toggle label="Matching only" checked={matchingOnly} onChange={setMatchingOnly} />
        {matcher && <span className="text-muted-foreground">{ix.current.seqs.length} matches</span>}
        {searchError && (
          <span role="alert" className="text-status-error">
            {searchError}
          </span>
        )}
        {saveError && (
          <span role="alert" className="text-status-error">
            Download failed: {saveError}
          </span>
        )}
        <Button size="xs" variant="ghost" className="ml-auto" onClick={() => void download()}>
          <Download aria-hidden />
          Download
        </Button>
      </div>
      {banner}
      {multi && <SourceLegend sources={dock.getState().sources(tab.id)} hidden={hidden} onToggle={toggleSource} />}
      <div
        ref={scrollRef}
        data-testid="log-scroller"
        onScroll={onScroll}
        className="min-h-0 flex-1 overflow-auto font-mono text-xs leading-[18px]"
      >
        <div className="relative w-full" style={{ height: virtualizer.getTotalSize() }}>
          {virtualizer.getVirtualItems().map((v) => (
            <div
              key={v.key}
              data-index={v.index}
              ref={wrap ? virtualizer.measureElement : undefined}
              data-testid="log-line"
              className={cn('absolute left-0 w-full px-2', wrap ? 'whitespace-pre-wrap break-all' : 'whitespace-pre')}
              style={{ transform: `translateY(${v.start}px)`, minHeight: LINE_HEIGHT }}
            >
              {multi && (
                <span className="mr-2 font-semibold">
                  <SourceDot source={sourceAt(seqAt(v.index))} className="mr-1 inline-block" />
                  {sourceAt(seqAt(v.index))}
                </span>
              )}
              <Highlighted text={buffer.atSeq(seqAt(v.index)) ?? ''} matcher={matcher} />
            </div>
          ))}
        </div>
      </div>
      {!follow && (
        <Button size="xs" className="absolute right-4 bottom-3 shadow" onClick={jump}>
          <ArrowDown aria-hidden />
          Jump to latest
        </Button>
      )}
    </div>
  )
}
