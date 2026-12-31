import type { Costs } from '@/transport/types'

/** The Prices form as typed: blank means no price. */
export interface PriceDraft {
  currency: string
  cpu: string
  memory: string
  gpu: { name: string; price: string }[]
}

const text = (v: number | undefined) => (v ? String(v) : '')

export const draftOf = (c: Costs | undefined): PriceDraft => ({
  currency: c?.currency ?? 'USD',
  cpu: text(c?.cpuCoreHour),
  memory: text(c?.memoryGiBHour),
  gpu: Object.entries(c?.gpuHour ?? {}).map(([name, price]) => ({ name, price: String(price) })),
})

function price(label: string, value: string): number {
  const n = Number(value)
  if (!Number.isFinite(n) || n < 0) throw new Error(`${label} must be a number, zero or more`)
  return n
}

/** costsOfDraft is what SaveSettings takes, undefined for the defaults. It throws on an invalid price. */
export function costsOfDraft(d: PriceDraft): Costs | undefined {
  const out: Costs = {}
  const currency = d.currency.trim()
  if (currency && currency !== 'USD') out.currency = currency
  const cpu = price('CPU core per hour', d.cpu)
  if (cpu) out.cpuCoreHour = cpu
  const memory = price('Memory GiB per hour', d.memory)
  if (memory) out.memoryGiBHour = memory
  const seen = new Set<string>()
  for (const row of d.gpu) {
    const name = row.name.trim()
    if (!name && !row.price.trim()) continue
    if (!name) throw new Error('Every GPU price needs a product, family or default')
    if (seen.has(name.toLowerCase())) throw new Error(`GPU ${name} is priced twice`)
    seen.add(name.toLowerCase())
    if (!row.price.trim()) throw new Error(`GPU ${name} price per hour must be a number, zero or more`)
    out.gpuHour = { ...out.gpuHour, [name]: price(`GPU ${name} price per hour`, row.price) }
  }
  return Object.keys(out).length ? out : undefined
}
