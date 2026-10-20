// Monaco is bundled locally and its workers are built by Vite (`?worker`):
// desktop mode loads nothing from a CDN. @monaco-editor/react defaults to a
// CDN loader, so loader.config({ monaco }) points it at the bundled copy.
// Imported lazily from main.tsx so the editor chunk stays off the startup path;
// the YAML editor arrives in Task 20.
import { loader } from '@monaco-editor/react'
import * as monaco from 'monaco-editor'
import EditorWorker from 'monaco-editor/editor/editor.worker?worker'
import JsonWorker from 'monaco-editor/language/json/json.worker?worker'

self.MonacoEnvironment = {
  getWorker(_workerId: string, label: string) {
    if (label === 'json') return new JsonWorker()
    return new EditorWorker()
  },
}

loader.config({ monaco })

export { monaco }
