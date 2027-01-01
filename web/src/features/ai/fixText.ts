import { parse, stringify } from 'yaml'

/** A run of lines that differ; at is its first line in the new text. */
export interface Change {
  at: number
  removed: string[]
  added: string[]
}

/** The most cells of the table that matches lines: beyond it, all is one run. */
const MAX_CELLS = 4_000_000

/** changedLines is what differs between two texts, by lines. */
export function changedLines(before: string, after: string): Change[] {
  const a = before.split('\n')
  const b = after.split('\n')
  let start = 0
  while (start < a.length && start < b.length && a[start] === b[start]) start++
  let end = 0
  while (end < a.length - start && end < b.length - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++
  const x = a.slice(start, a.length - end)
  const y = b.slice(start, b.length - end)
  if (!x.length && !y.length) return []
  if (x.length * y.length > MAX_CELLS) return [{ at: start + 1, removed: x, added: y }]
  // common[i][j] is the most lines x from i and y from j have in common.
  const common = Array.from({ length: x.length + 1 }, () => new Uint32Array(y.length + 1))
  for (let i = x.length - 1; i >= 0; i--) {
    for (let j = y.length - 1; j >= 0; j--) {
      common[i][j] = x[i] === y[j] ? common[i + 1][j + 1] + 1 : Math.max(common[i + 1][j], common[i][j + 1])
    }
  }
  const out: Change[] = []
  let run: Change | null = null
  for (let i = 0, j = 0; i < x.length || j < y.length; ) {
    if (i < x.length && j < y.length && x[i] === y[j]) {
      run = null
      i++
      j++
      continue
    }
    if (!run) out.push((run = { at: start + j + 1, removed: [], added: [] }))
    if (j >= y.length || (i < x.length && common[i + 1][j] >= common[i][j + 1])) run.removed.push(x[i++])
    else run.added.push(y[j++])
  }
  return out
}

/**
 * kubectlApply is the command that applies patch by hand. The here-document
 * ends at a word the patch does not contain, so that none of it can run as a
 * command, whatever a terminal takes for a line break.
 */
export function kubectlApply(patch: string): string {
  let end = 'SPAR_EOF'
  for (let n = 1; patch.includes(end); n++) end = `SPAR_EOF_${n}`
  return `kubectl apply -f - <<'${end}'\n${patch.replace(/\n+$/, '')}\n${end}`
}

const LAST_APPLIED = 'kubectl.kubernetes.io/last-applied-configuration'

type Fields = Record<string, unknown>

/** copy makes to[key] what from[key] is, absent included. */
function copy(to: Fields, from: Fields | undefined, key: string) {
  if (from && key in from) to[key] = from[key]
  else delete to[key]
}

/**
 * keepServerFields is the fix with the status and the last-applied annotation
 * of the latest object, which a fix never changes: re-applying it after a
 * conflict must not put old ones back.
 */
export function keepServerFields(fix: string, latest: string): string {
  const next = parse(fix, { intAsBigInt: true }) as Fields & { metadata: Fields & { annotations?: Fields } }
  const live = parse(latest, { intAsBigInt: true }) as typeof next
  const before = stringify(next)
  copy(next, live, 'status')
  if (next.metadata) {
    const annotations = { ...next.metadata.annotations }
    copy(annotations, live.metadata?.annotations, LAST_APPLIED)
    if (Object.keys(annotations).length) next.metadata.annotations = annotations
    else delete next.metadata.annotations
  }
  if (stringify(next) === before) return fix
  // Apply reads YAML as Go does, where more plain words are not strings and
  // more characters break a line: quote every string and escape those.
  return stringify(next, { version: '1.1', lineWidth: 0, defaultStringType: 'QUOTE_DOUBLE' }).replace(
    /[\u0085\u2028\u2029]/g,
    (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, '0')}`,
  )
}
