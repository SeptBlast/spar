// The single entry point for Monaco. Later tasks import Editor/DiffEditor
// from here, never from @monaco-editor/react directly, so the loader is
// always configured first.
//
// Monaco is bundled locally and its workers are built by Vite (`?worker`):
// desktop mode loads nothing from a CDN. @monaco-editor/react defaults to a
// CDN loader; loader.config({ monaco }) points it at this bundled copy.
// Only the editor API plus the YAML and JSON languages are pulled in.
import { DiffEditor, Editor, loader } from '@monaco-editor/react'
import * as monaco from 'monaco-editor/editor/editor.api'
import 'monaco-editor/languages/definitions/yaml/register'
import 'monaco-editor/languages/features/json/register'
// The context menu (Explain). It replaces the native one, so copy and paste come too.
import 'monaco-editor/editor/contrib/clipboard/browser/clipboard'
import 'monaco-editor/editor/contrib/contextmenu/browser/contextmenu'
import EditorWorker from 'monaco-editor/editor/editor.worker?worker'
import JsonWorker from 'monaco-editor/language/json/json.worker?worker'

self.MonacoEnvironment = {
  getWorker(_workerId: string, label: string) {
    if (label === 'json') return new JsonWorker()
    return new EditorWorker()
  },
}

loader.config({ monaco })

export { DiffEditor, Editor, monaco }
