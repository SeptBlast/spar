import { describe, expect, it } from 'vitest'
import { parseCommand } from './parseCommand'

describe('parseCommand', () => {
  it.each([
    [`printf '%s\\n' 'hello world'`, ['printf', '%s\\n', 'hello world']],
    [`sh -c "echo \\"$HOME\\" \\$X a\\b"`, ['sh', '-c', 'echo "$HOME" $X a\\b']],
    [`a\\ b '' x"y z"'w'  `, ['a b', '', 'xy zw']],
    ['   ', []],
  ])('splits %s', (line, args) => {
    expect(parseCommand(line)).toEqual(args)
  })

  it.each([`echo 'open`, `echo "open`, 'echo \\'])('refuses %s', (line) => {
    expect(parseCommand(line)).toBeNull()
  })
})
