import { X } from 'lucide-react'
import { Button } from '@/components/ui/button'
import type { PriceDraft } from './priceDraft'

const INPUT = 'rounded border bg-background px-2 py-1'

/**
 * Settings ▸ Prices: the default prices, or one cluster's. `own` is the chosen
 * cluster's prices, null while it uses the default ones.
 */
export function ClusterPriceSettings({
  clusters,
  selected,
  onSelect,
  defaults,
  onDefaults,
  own,
  onOwn,
}: {
  clusters: { id: string; name: string }[]
  /** A cluster ID, or '' for the default prices. */
  selected: string
  onSelect(id: string): void
  defaults: PriceDraft
  onDefaults(draft: PriceDraft): void
  own: PriceDraft | null
  onOwn(draft: PriceDraft | null): void
}) {
  return (
    <>
      <p className="text-muted-foreground">
        The Cost view prices what pods request, not what they use. A month is 730 hours.
      </p>
      <label className="flex items-center gap-2">
        <span className="font-medium">Prices for</span>
        <select className={INPUT} value={selected} onChange={(e) => onSelect(e.target.value)}>
          <option value="">Default</option>
          {clusters.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
      </label>
      {selected === '' ? (
        <PriceSettings draft={defaults} onChange={onDefaults} />
      ) : (
        <>
          <label className="inline-flex items-center gap-2">
            <input type="checkbox" checked={!own} onChange={(e) => onOwn(e.target.checked ? null : defaults)} />
            Use default prices
          </label>
          {own ? (
            <PriceSettings key={selected} draft={own} onChange={onOwn} />
          ) : (
            <p className="text-muted-foreground">This cluster is priced with the default prices.</p>
          )}
        </>
      )}
    </>
  )
}

/** The prices form: what the Cost view charges per hour of requests. */
function PriceSettings({ draft, onChange }: { draft: PriceDraft; onChange(draft: PriceDraft): void }) {
  const set = (p: Partial<PriceDraft>) => onChange({ ...draft, ...p })
  const setRow = (i: number, p: Partial<PriceDraft['gpu'][number]>) =>
    set({ gpu: draft.gpu.map((r, j) => (j === i ? { ...r, ...p } : r)) })
  const field = (label: string, key: 'currency' | 'cpu' | 'memory') => (
    <label className="grid gap-1">
      <span className="font-medium">{label}</span>
      <input
        inputMode={key === 'currency' ? undefined : 'decimal'}
        className={`w-40 ${INPUT}`}
        value={draft[key]}
        onChange={(e) => set({ [key]: e.target.value })}
      />
    </label>
  )
  return (
    <>
      {field('Currency', 'currency')}
      {field('CPU core per hour', 'cpu')}
      {field('Memory GiB per hour', 'memory')}
      <fieldset className="grid gap-1">
        <legend className="mb-1 font-medium">GPU per hour</legend>
        {draft.gpu.map((row, i) => (
          <div key={i} className="flex items-center gap-2">
            <input
              aria-label={`GPU ${i + 1} name`}
              placeholder="H100, Hopper or default"
              className={`w-56 ${INPUT}`}
              value={row.name}
              onChange={(e) => setRow(i, { name: e.target.value })}
            />
            <input
              aria-label={`GPU ${i + 1} price per hour`}
              inputMode="decimal"
              className={`w-28 ${INPUT}`}
              value={row.price}
              onChange={(e) => setRow(i, { price: e.target.value })}
            />
            <Button
              size="icon-xs"
              variant="ghost"
              aria-label={`Remove GPU price ${i + 1}`}
              onClick={() => set({ gpu: draft.gpu.filter((_, j) => j !== i) })}
            >
              <X />
            </Button>
          </div>
        ))}
        <Button
          variant="outline"
          size="xs"
          className="justify-self-start"
          onClick={() => set({ gpu: [...draft.gpu, { name: '', price: '' }] })}
        >
          Add GPU price
        </Button>
        <span className="text-muted-foreground">
          By GPU product (H100), family (Hopper) or default, looked up in that order.
        </span>
      </fieldset>
    </>
  )
}
