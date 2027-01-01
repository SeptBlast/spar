import { describe, expect, it, vi } from 'vitest'

const config = vi.fn()
vi.mock('@monaco-editor/react', () => ({
  loader: { config },
  Editor: () => null,
  DiffEditor: () => null,
}))
vi.mock('monaco-editor/editor/editor.api', () => ({ editor: {}, languages: {} }))
vi.mock('monaco-editor/languages/definitions/yaml/register', () => ({}))
vi.mock('monaco-editor/languages/features/json/register', () => ({}))
vi.mock('monaco-editor/editor/contrib/clipboard/browser/clipboard', () => ({}))
vi.mock('monaco-editor/editor/contrib/contextmenu/browser/contextmenu', () => ({}))
vi.mock('monaco-editor/editor/editor.worker?worker', () => ({ default: class {} }))
vi.mock('monaco-editor/language/json/json.worker?worker', () => ({ default: class {} }))

describe('lib/monaco', () => {
  it('points the loader at the bundled monaco and re-exports the editors', async () => {
    const mod = await import('./monaco')
    expect(config).toHaveBeenCalledWith({ monaco: mod.monaco })
    expect(mod.Editor).toBeTypeOf('function')
    expect(mod.DiffEditor).toBeTypeOf('function')
  })
})
