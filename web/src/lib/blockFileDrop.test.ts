import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { blockFileDrop } from './blockFileDrop'

function drag(type: 'dragover' | 'drop', types: string[], target: EventTarget = document.body) {
  const e = new Event(type, { bubbles: true, cancelable: true })
  const dataTransfer = { types, dropEffect: 'copy' }
  Object.defineProperty(e, 'dataTransfer', { value: dataTransfer })
  target.dispatchEvent(e)
  return { e, dataTransfer }
}

describe('blockFileDrop', () => {
  let off: () => void
  beforeEach(() => {
    off = blockFileDrop(document)
  })
  afterEach(() => off())

  it.each(['dragover', 'drop'] as const)('cancels a file %s so the webview does not navigate', (type) => {
    expect(drag(type, ['Files']).e.defaultPrevented).toBe(true)
  })

  it('shows that dropping a file does nothing', () => {
    expect(drag('dragover', ['Files']).dataTransfer.dropEffect).toBe('none')
  })

  it.each(['dragover', 'drop'] as const)('leaves a non-file %s alone', (type) => {
    expect(drag(type, ['text/plain']).e.defaultPrevented).toBe(false)
  })

  it('does not override an inner target that accepts the drag', () => {
    const inner = document.body.appendChild(document.createElement('div'))
    inner.addEventListener('dragover', (e) => e.preventDefault())
    const r = drag('dragover', ['Files'], inner)
    expect(r.dataTransfer.dropEffect).toBe('copy')
    inner.remove()
  })
})
