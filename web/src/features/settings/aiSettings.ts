import type { AIProvider, AISettings } from '@/transport/types'
import { originOf } from './metricsSource'

/**
 * A provider being edited. row names it while it is: its name changes with
 * every keystroke, and can pass through another's. saved says config.yaml has
 * it, under storedURL.
 */
export type AIRow = AIProvider & { row: number; saved?: boolean; storedURL?: string }

/** The AI settings being edited; the default is a row, not a name. */
export type AIForm = Omit<AISettings, 'providers' | 'default'> & { providers: AIRow[]; defaultRow?: number }

/** Typed keys not stored yet, by row. */
export type AIKeys = Record<number, string>

/** keys without row's. */
export function withoutKey(keys: AIKeys, row: number): AIKeys {
  const rest = { ...keys }
  delete rest[row]
  return rest
}

let rows = 0
export const newRow = (p: AIProvider): AIRow => ({ ...p, row: ++rows })

/** The origin a provider's key is bound to. */
export const keyOrigin = (p: AIProvider) =>
  originOf(p.baseURL || (p.kind === 'anthropic' ? 'https://api.anthropic.com' : undefined))

export const urlMoved = (p: AIRow) => p.storedURL !== undefined && p.storedURL !== keyOrigin(p)

/** The form with what config.yaml now has: which rows it holds, and what Spar sets. */
export function withStored(form: AIForm, stored: AISettings | undefined): AIForm {
  return {
    ...form,
    providers: form.providers.map((p) => {
      const now = stored?.providers?.find((x) => x.name === p.name)
      return now
        ? { ...p, saved: true, storedURL: keyOrigin(now), keySaved: now.keySaved, toolUse: now.toolUse }
        : p
    }),
  }
}

export function toForm(ai?: AISettings): AIForm {
  const { providers = [], default: name, ...rest } = ai ?? { providers: [], preview: 'first' as const, redact: [] }
  const form = withStored({ ...rest, providers: providers.map(newRow) }, ai)
  return { ...form, defaultRow: form.providers.find((p) => p.name === name)?.row }
}

/** The settings as SaveSettings takes them, blank redaction lines dropped. */
export function fromForm({ providers, defaultRow, redact, ...rest }: AIForm): AISettings {
  return {
    ...rest,
    redact: redact?.filter((p) => p.trim() !== ''),
    default: providers.find((p) => p.row === defaultRow)?.name,
    providers: providers.map(({ row: _row, saved: _saved, storedURL: _url, ...p }) => p),
  }
}
