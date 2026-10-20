import { ChevronDown } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Input } from '@/components/ui/input'
import { usePane, usePanes } from '@/state/panes'
import type { SparError } from '@/transport/transport'
import { useNamespaceOptions } from './useSubscription'

/** Search input debounce. */
const SEARCH_DEBOUNCE_MS = 150

interface FiltersProps {
  paneId: string
  /** An `invalid` error from the pane's Subscribe (bad label selector). */
  selectorError?: SparError | null
}

/** The filter bar of a pane: namespaces, label selector and search. */
export function Filters({ paneId, selectorError }: FiltersProps) {
  const pane = usePane(paneId)
  const update = usePanes((s) => s.update)
  const { options, restricted } = useNamespaceOptions(paneId)
  const selected = pane?.namespaces ?? []

  const paneSelector = pane?.labelSelector ?? ''
  const paneSearch = pane?.search ?? ''

  // The inputs hold the user's edits; the pane is the source of truth. When
  // the pane value changes from outside (workspace restore, linked panes),
  // adopt it during render so a pending edit never overwrites it.
  const [selector, setSelector] = useState(paneSelector)
  const [search, setSearch] = useState(paneSearch)
  const [seen, setSeen] = useState({ selector: paneSelector, search: paneSearch })
  if (seen.selector !== paneSelector || seen.search !== paneSearch) {
    if (seen.selector !== paneSelector) setSelector(paneSelector)
    if (seen.search !== paneSearch) setSearch(paneSearch)
    setSeen({ selector: paneSelector, search: paneSearch })
  }

  // Label selector: applied on Enter or blur, so half-typed selectors are not sent.
  const applySelector = () => {
    if (selector.trim() !== paneSelector) update(paneId, { labelSelector: selector.trim() })
  }

  // Search: the user's edits are debounced into the pane. The effect runs
  // only for local edits: an outside change was adopted above, so it is
  // already equal to paneSearch here.
  useEffect(() => {
    if (search === paneSearch) return
    const t = setTimeout(() => update(paneId, { search }), SEARCH_DEBOUNCE_MS)
    return () => clearTimeout(t)
  }, [search, paneSearch, paneId, update])

  const toggleNs = (ns: string, on: boolean) => {
    const next = on ? [...selected, ns] : selected.filter((x) => x !== ns)
    update(paneId, { namespaces: next, selection: null })
  }

  const label =
    selected.length === 0 ? 'All namespaces' : selected.length === 1 ? selected[0] : `${selected.length} namespaces`
  // Selected namespaces stay listed even if they no longer exist.
  const listed = [...new Set([...options, ...selected])]

  return (
    <div className="flex shrink-0 flex-wrap items-start gap-2 border-b px-2 py-1.5 text-xs">
      <div className="flex flex-col">
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="outline" size="sm" className="h-7 gap-1 px-2 text-xs" aria-label="Namespaces">
              {label}
              <ChevronDown className="size-3" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="max-h-80 overflow-y-auto">
            <DropdownMenuCheckboxItem
              checked={selected.length === 0}
              onCheckedChange={() => update(paneId, { namespaces: [], selection: null })}
              onSelect={(e) => e.preventDefault()}
            >
              All namespaces
            </DropdownMenuCheckboxItem>
            <DropdownMenuSeparator />
            {listed.map((ns) => (
              <DropdownMenuCheckboxItem
                key={ns}
                checked={selected.includes(ns)}
                onCheckedChange={(v) => toggleNs(ns, Boolean(v))}
                onSelect={(e) => e.preventDefault()}
              >
                {ns}
              </DropdownMenuCheckboxItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
        {restricted && (
          <span role="note" className="mt-0.5 text-[11px] text-muted-foreground">
            No permission to list namespaces
          </span>
        )}
      </div>

      <div className="flex min-w-48 flex-1 flex-col">
        <Input
          aria-label="Label selector"
          placeholder="Label selector, e.g. app=web,tier!=db"
          className="h-7 text-xs md:text-xs"
          value={selector}
          aria-invalid={selectorError ? true : undefined}
          onChange={(e) => setSelector(e.target.value)}
          onBlur={applySelector}
          onKeyDown={(e) => {
            if (e.key === 'Enter') applySelector()
          }}
        />
        {selectorError && (
          <span role="alert" className="mt-0.5 text-[11px] text-status-error">
            {selectorError.message}
          </span>
        )}
      </div>

      <Input
        aria-label="Search"
        type="search"
        placeholder="Search"
        className="h-7 w-48 text-xs md:text-xs"
        value={search}
        onChange={(e) => setSearch(e.target.value)}
      />
    </div>
  )
}
