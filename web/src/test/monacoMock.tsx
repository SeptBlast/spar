// A jsdom stand-in for @/lib/monaco: the real Monaco needs layout and web
// workers. Use with vi.mock('@/lib/monaco', () => import('@/test/monacoMock')).

import { useEffect } from 'react'

/** The markers set per owner, and the lines the editor was asked to show. */
export const editorLog = {
  markers: {} as Record<string, unknown[]>,
  revealed: [] as number[],
  /** The context-menu actions of the editor, by id. */
  actions: {} as Record<string, { label: string; run(editor: unknown): void }>,
  /** Where the cursor is. */
  cursor: { lineNumber: 1, column: 1 },
}

// The text of the last Editor rendered.
let text = ''
const setText = (value: string) => {
  text = value
}
const lineStart = (line: number) => text.split('\n').slice(0, line - 1).reduce((n, l) => n + l.length + 1, 0)

export const monaco = {
  MarkerSeverity: { Warning: 4, Error: 8 },
  editor: {
    setModelMarkers(_model: unknown, owner: string, markers: unknown[]) {
      editorLog.markers[owner] = markers
    },
  },
}

const fakeEditor = {
  getModel: () => ({
    getValue: () => text,
    getLineContent: (line: number) => text.split('\n')[line - 1] ?? '',
    getOffsetAt: (p: { lineNumber: number; column: number }) => lineStart(p.lineNumber) + p.column - 1,
  }),
  getSelection: () => ({ getStartPosition: () => editorLog.cursor }),
  addAction(a: { id: string; label: string; run(editor: unknown): void }) {
    editorLog.actions[a.id] = a
    return { dispose: () => delete editorLog.actions[a.id] }
  },
  revealLineInCenter: (line: number) => editorLog.revealed.push(line),
  setPosition: () => {},
  focus: () => {},
}

interface EditorProps {
  onMount?(editor: typeof fakeEditor): void
  value?: string
  language?: string
  onChange?(value: string | undefined): void
  options?: { readOnly?: boolean }
}

export function Editor({ value, language, onChange, onMount, options }: EditorProps) {
  // Once, like the real editor.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => onMount?.(fakeEditor), [])
  useEffect(() => setText(value ?? ''), [value])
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
