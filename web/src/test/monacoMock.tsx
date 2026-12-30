// A jsdom stand-in for @/lib/monaco: the real Monaco needs layout and web
// workers. Use with vi.mock('@/lib/monaco', () => import('@/test/monacoMock')).

import { useEffect } from 'react'

/** The markers set per owner, and the lines the editor was asked to show. */
export const editorLog = {
  markers: {} as Record<string, unknown[]>,
  revealed: [] as number[],
}

export const monaco = {
  MarkerSeverity: { Warning: 4, Error: 8 },
  editor: {
    setModelMarkers(_model: unknown, owner: string, markers: unknown[]) {
      editorLog.markers[owner] = markers
    },
  },
}

const fakeEditor = {
  getModel: () => ({}),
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
