import { Input } from '@/components/ui/input'

/**
 * The type-to-confirm field of a production cluster (spec §5.7). `cluster`
 * names it when a dialog spans several clusters.
 */
export function TypedConfirm({
  phrase,
  cluster,
  value,
  onChange,
}: {
  phrase: string
  cluster?: string
  value: string
  onChange(value: string): void
}) {
  return (
    <label className="grid gap-1.5 text-sm">
      <span>
        {cluster ? `${cluster} is` : 'This is'} a production cluster. Type{' '}
        <code className="rounded bg-muted px-1 font-mono">{phrase}</code> to confirm.
      </span>
      <Input
        aria-label={`Type ${phrase} to confirm${cluster ? ` on ${cluster}` : ''}`}
        autoComplete="off"
        spellCheck={false}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
    </label>
  )
}
