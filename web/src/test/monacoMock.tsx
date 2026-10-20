// A jsdom stand-in for @/lib/monaco: the real Monaco needs layout and web
// workers. Use with vi.mock('@/lib/monaco', () => import('@/test/monacoMock')).

interface EditorProps {
  value?: string
  language?: string
  onChange?(value: string | undefined): void
  options?: { readOnly?: boolean }
}

export function Editor({ value, language, onChange, options }: EditorProps) {
  return (
    <textarea
      aria-label="YAML editor"
      data-language={language}
      value={value ?? ''}
      readOnly={options?.readOnly}
      onChange={(e) => onChange?.(e.target.value)}
    />
  )
}

interface DiffEditorProps {
  original?: string
  modified?: string
  language?: string
}

export function DiffEditor({ original, modified, language }: DiffEditorProps) {
  return (
    <div data-testid="diff-editor" data-language={language}>
      <pre data-testid="diff-original">{original}</pre>
      <pre data-testid="diff-modified">{modified}</pre>
    </div>
  )
}
