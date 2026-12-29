/**
 * parseCommand splits a command line into arguments as a POSIX shell quotes
 * them: whitespace separates, '…' is literal, "…" keeps spaces and escapes
 * \" \\ \$ and \`, and a backslash elsewhere takes the next character.
 * Nothing is expanded or evaluated. null: a quote or a final backslash is
 * left open.
 */
export function parseCommand(line: string): string[] | null {
  const args: string[] = []
  // null between arguments: '' is an (empty) argument of its own.
  let arg: string | null = null
  let quote = ''
  for (let i = 0; i < line.length; i++) {
    const c = line[i]
    if (quote) {
      if (c === quote) quote = ''
      else if (quote === '"' && c === '\\' && i + 1 < line.length && '"\\$`'.includes(line[i + 1])) arg += line[++i]
      else arg += c
    } else if (/\s/.test(c)) {
      if (arg !== null) args.push(arg)
      arg = null
    } else if (c === '"' || c === "'") {
      quote = c
      arg ??= ''
    } else if (c === '\\') {
      if (i + 1 === line.length) return null
      arg = (arg ?? '') + line[++i]
    } else arg = (arg ?? '') + c
  }
  if (quote) return null
  if (arg !== null) args.push(arg)
  return args
}
