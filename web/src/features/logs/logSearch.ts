/**
 * A compiled log search: `test` filters lines, `split` cuts a line into
 * plain and matched parts for highlighting (rendered as React text, never
 * HTML). Matching is case-insensitive. Plain queries match literally.
 */
export interface LogMatcher {
  key: string
  test(line: string): boolean
  split(line: string): { text: string; match: boolean }[]
}

export type CompileResult = { matcher: LogMatcher | null; error: string | null }

const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

/** compileSearch builds a matcher; an empty query matches nothing (null). */
export function compileSearch(query: string, regex: boolean): CompileResult {
  if (query === '') return { matcher: null, error: null }
  let re: RegExp
  try {
    re = new RegExp(regex ? query : escape(query), 'gi')
  } catch (e) {
    return { matcher: null, error: `Invalid regex: ${e instanceof Error ? e.message : String(e)}` }
  }
  return {
    error: null,
    matcher: {
      key: `${regex ? 're' : 'lit'}:${query}`,
      test(line) {
        re.lastIndex = 0
        return re.test(line)
      },
      split(line) {
        const out: { text: string; match: boolean }[] = []
        re.lastIndex = 0
        let last = 0
        let m: RegExpExecArray | null
        while ((m = re.exec(line)) !== null) {
          if (m[0] === '') {
            // A zero-length match (e.g. `^` or `a*`): step past it.
            re.lastIndex++
            continue
          }
          if (m.index > last) out.push({ text: line.slice(last, m.index), match: false })
          out.push({ text: m[0], match: true })
          last = m.index + m[0].length
        }
        if (last < line.length) out.push({ text: line.slice(last), match: false })
        return out
      },
    },
  }
}
