import { describe, expect, it, vi } from 'vitest'
import { buildCommands, type CommandContext } from './commands'

describe('the Ask command', () => {
  it('opens the dialog, where there is one to open', () => {
    const ask = vi.fn()
    const ctx = (run: object) => ({ clusters: [], types: [], gvr: null, rows: [], selection: null, run }) as unknown as CommandContext
    buildCommands(ctx({ ask })).find((c) => c.title === 'Ask…')!.run()
    expect(ask).toHaveBeenCalled()
    expect(buildCommands(ctx({})).some((c) => c.id === 'view:ask')).toBe(false)
  })
})
