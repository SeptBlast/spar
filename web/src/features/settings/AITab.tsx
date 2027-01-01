import { useState, type Dispatch, type SetStateAction } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { isCancelled, toSparError } from '@/transport/transport'
import type { AIProvider, AIProviderStatus, AISettings } from '@/transport/types'
import { fromForm, keyOrigin, newRow, urlMoved, withoutKey, type AIForm, type AIKeys, type AIRow } from './aiSettings'

const PRESETS: AIProvider[] = [
  // The anthropic-sdk-go's current Sonnet model constant.
  { name: 'Claude', kind: 'anthropic', model: 'claude-sonnet-5-5' },
  { name: 'OpenAI', kind: 'openaicompat', baseURL: 'https://api.openai.com/v1', model: '' },
  { name: 'Ollama', kind: 'openaicompat', baseURL: 'http://localhost:11434/v1', model: '', local: true },
]

const INPUT = 'rounded border bg-background px-2 py-1'

/** A preset under a name no other provider has. */
function added(preset: AIProvider, providers: AIProvider[]): AIRow {
  let name = preset.name
  for (let i = 2; providers.some((p) => p.name === name); i++) name = `${preset.name} ${i}`
  return newRow({ ...preset, name })
}

const numberOf = (v: string) => (v === '' ? undefined : Number(v))

/**
 * Settings → AI: the providers and their keys. Edits are saved with the
 * dialog's Save, except that Test saves them first, as it asks the saved
 * provider, and Remove key acts at once. A saved key is never read back.
 */
export function AITab({
  value,
  keys,
  busy,
  onBusy,
  onChange,
  onKeys,
  onStored,
}: {
  value: AIForm
  /** Keys typed and not stored yet. */
  keys: AIKeys
  /** The dialog is saving, or a Test or Remove key is running. */
  busy: boolean
  /** A Test or Remove key started or ended. */
  onBusy(busy: boolean): void
  onChange(ai: AIForm): void
  onKeys: Dispatch<SetStateAction<AIKeys>>
  /** The backend stored these AI settings. */
  onStored(ai: AISettings | undefined): void
}) {
  const t = useTransport()
  const [status, setStatus] = useState<{ row: number; text: string; ok: boolean } | null>(null)
  const { providers } = value

  const patch = (row: number, p: Partial<AIProvider>) =>
    onChange({ ...value, providers: providers.map((x) => (x.row === row ? { ...x, ...p } : x)) })

  const dropKey = (row: number) => onKeys((k) => withoutKey(k, row))

  const remove = (row: number) => {
    dropKey(row)
    onChange({
      ...value,
      providers: providers.filter((p) => p.row !== row),
      defaultRow: value.defaultRow === row ? undefined : value.defaultRow,
    })
  }

  const run = async (row: number, action: () => Promise<void>) => {
    onBusy(true)
    setStatus(null)
    try {
      await action()
    } catch (e) {
      // A declined confirmation says nothing.
      if (!isCancelled(e)) setStatus({ row, text: toSparError(e).message, ok: false })
    }
    onBusy(false)
  }

  const stored = async () => onStored((await t.call('GetSettings')).ai)

  const test = (p: AIRow) =>
    run(p.row, async () => {
      const { row, name } = p
      await t.call('SaveSettings', { ...(await t.call('GetSettings')), ai: fromForm(value) })
      await stored()
      if (keys[row]) {
        await t.call('SetAIKey', name, keys[row], keyOrigin(p))
        dropKey(row)
      }
      const st: AIProviderStatus = await t.call('TestAIProvider', name)
      await stored()
      setStatus({
        row,
        ok: !st.problem,
        text:
          st.problem ?? (st.toolUse ? 'Connected; tool use works.' : 'Connected; no tool use, so Ask is unavailable.'),
      })
    })

  const removeKey = (p: AIRow) =>
    run(p.row, async () => {
      // The saved key's provider, whatever is typed in the URL field now.
      await t.call('SetAIKey', p.name, '', p.storedURL ?? keyOrigin(p))
      await stored()
    })

  return (
    <>
      <p className="text-muted-foreground">
        {providers.length === 0 && 'AI is off until a provider is added. '}
        Nothing is sent to a provider until you ask for it. Keys are kept in the macOS Keychain.
      </p>
      <div className="flex gap-2">
        {PRESETS.map((preset) => (
          <Button
            key={preset.name}
            variant="outline"
            size="sm"
            onClick={() => onChange({ ...value, providers: [...providers, added(preset, providers)] })}
          >
            Add {preset.name}
          </Button>
        ))}
      </div>
      {providers.map((p, i) => {
        const label = p.name || `Provider ${i + 1}`
        const text = (title: string, field: 'baseURL' | 'model', hint?: string) => (
          <label className="grid gap-1">
            <span className="font-medium">{title}</span>
            <input
              aria-label={`${label} ${title.toLowerCase().replace('url', 'URL')}`}
              className={`${INPUT} font-mono`}
              placeholder={hint}
              value={p[field] ?? ''}
              onChange={(e) => patch(p.row, { [field]: e.target.value.trim() })}
            />
          </label>
        )
        const num = (title: string, field: 'priceInPerMTok' | 'priceOutPerMTok') => (
          <label className="grid gap-1">
            <span className="font-medium">{title}</span>
            <input
              type="number"
              min={0}
              step="any"
              aria-label={`${label} ${title.split(' (')[0].toLowerCase()}`}
              className={`${INPUT} w-32`}
              value={p[field] ?? ''}
              onChange={(e) => patch(p.row, { [field]: numberOf(e.target.value) })}
            />
          </label>
        )
        return (
          <fieldset key={p.row} className="grid gap-2 rounded border p-2">
            <legend className="px-1 font-medium">{label}</legend>
            <div className="grid grid-cols-2 gap-2">
              <label className="grid gap-1">
                <span className="font-medium">Name</span>
                <input
                  aria-label={`${label} name`}
                  className={INPUT}
                  readOnly={p.saved}
                  value={p.name}
                  onChange={(e) => patch(p.row, { name: e.target.value })}
                />
              </label>
              <label className="grid gap-1">
                <span className="font-medium">Kind</span>
                <select
                  aria-label={`${label} kind`}
                  className={INPUT}
                  value={p.kind}
                  onChange={(e) => patch(p.row, { kind: e.target.value as AIProvider['kind'] })}
                >
                  <option value="anthropic">Claude API</option>
                  <option value="openaicompat">OpenAI-compatible</option>
                </select>
              </label>
              {text('Base URL', 'baseURL', p.kind === 'anthropic' ? 'https://api.anthropic.com' : 'https://…/v1')}
              {text('Model', 'model')}
            </div>
            <label className="inline-flex items-center gap-2">
              <input
                type="checkbox"
                aria-label={`${label} local`}
                checked={!!p.local}
                onChange={(e) => patch(p.row, { local: e.target.checked || undefined })}
              />
              Local: requests stay on your own infrastructure (allowed on “local only” clusters)
            </label>
            <div className="flex flex-wrap gap-2">
              {/* Not a number input: the backend takes whole numbers only. */}
              <label className="grid gap-1">
                <span className="font-medium">Context window (tokens)</span>
                <input
                  inputMode="numeric"
                  aria-label={`${label} context window`}
                  className={`${INPUT} w-32`}
                  value={p.contextWindow ?? ''}
                  onChange={(e) => {
                    const v = e.target.value.replace(/\D/g, '')
                    patch(p.row, { contextWindow: numberOf(v) })
                  }}
                />
              </label>
              {num('Input price (per million tokens)', 'priceInPerMTok')}
              {num('Output price (per million tokens)', 'priceOutPerMTok')}
            </div>
            <div className="flex items-end gap-2">
              <label className="grid gap-1">
                <span className="font-medium">API key</span>
                <input
                  type="password"
                  autoComplete="off"
                  aria-label={`${label} API key`}
                  className={`${INPUT} w-64`}
                  disabled={busy}
                  value={keys[p.row] ?? ''}
                  onChange={(e) => {
                    const key = e.target.value
                    onKeys((k) => ({ ...k, [p.row]: key }))
                  }}
                />
              </label>
              <span data-testid={`${label} key status`} className="py-1 text-muted-foreground">
                {keys[p.row]
                  ? 'Saved with Save or Test'
                  : !p.keySaved
                    ? 'Not set'
                    : urlMoved(p)
                      ? 'Removed on Save: the URL changed'
                      : 'Saved'}
              </span>
              {p.keySaved && (
                <Button variant="ghost" size="sm" aria-label={`Remove ${label} key`} disabled={busy} onClick={() => void removeKey(p)}>
                  Remove key
                </Button>
              )}
            </div>
            <div className="flex items-center gap-2">
              <Button variant="outline" size="sm" aria-label={`Test ${label}`} disabled={busy} onClick={() => void test(p)}>
                Test
              </Button>
              <span className="text-muted-foreground">Saves the AI settings, then sends one small request.</span>
              <Button variant="ghost" size="sm" className="ml-auto" aria-label={`Remove ${label}`} onClick={() => remove(p.row)}>
                Remove
              </Button>
            </div>
            {status?.row === p.row && (
              <p role="status" className={status.ok ? 'text-status-ok' : 'text-status-error'}>
                {status.text}
              </p>
            )}
          </fieldset>
        )
      })}
      <label className="grid gap-1">
        <span className="font-medium">Default provider</span>
        <select
          aria-label="Default provider"
          className={`${INPUT} w-64`}
          value={value.defaultRow ?? ''}
          onChange={(e) => onChange({ ...value, defaultRow: numberOf(e.target.value) })}
        >
          <option value="">First in the list</option>
          {providers.map((p) => (
            <option key={p.row} value={p.row}>
              {p.name}
            </option>
          ))}
        </select>
      </label>
      <label className="grid gap-1">
        <span className="font-medium">Preview before sending</span>
        <select
          aria-label="Preview before sending"
          className={`${INPUT} w-64`}
          value={value.preview ?? 'first'}
          onChange={(e) => onChange({ ...value, preview: e.target.value as AISettings['preview'] })}
        >
          <option value="always">Always</option>
          <option value="first">First request of a session</option>
          <option value="never">Never</option>
        </select>
      </label>
      <label className="grid gap-1">
        <span className="font-medium">Redaction patterns</span>
        <textarea
          aria-label="Redaction patterns"
          rows={3}
          className={`${INPUT} font-mono`}
          placeholder="One Go regular expression per line, added to the built-in patterns"
          value={value.redact?.join('\n') ?? ''}
          onChange={(e) => onChange({ ...value, redact: e.target.value.split('\n') })}
        />
      </label>
      <label className="inline-flex items-center gap-2">
        <input
          type="checkbox"
          checked={!!value.logContent}
          onChange={(e) => onChange({ ...value, logContent: e.target.checked || undefined })}
        />
        Log AI requests and replies
      </label>
    </>
  )
}
