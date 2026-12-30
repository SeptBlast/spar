import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { SparProvider } from '@/app/SparContext'
import { editorLog } from '@/test/monacoMock'
import { renderWithSpar } from '@/test/spar'
import type { KubeObject, ObjectRef, YAMLValidation } from '@/transport/types'
import { VALIDATE_DEBOUNCE_MS } from './useYamlValidation'
import { YamlEditor } from './YamlEditor'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const REF: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'configmaps' }, namespace: 'default', name: 'cfg' }
const obj = (yaml: string): KubeObject => ({ ref: REF, yaml, resourceVersion: '1', kind: 'ConfigMap' })

/** Flags any YAML that says "bad" on its second line. */
const validate = async (_cluster: string, yaml: string): Promise<YAMLValidation> => ({
  available: true,
  reason: '',
  markers: yaml.includes('bad')
    ? [{ line: 2, column: 1, endColumn: 4, severity: 'error', message: 'unknown field "bad"' }]
    : [],
})

const editor = () => screen.findByRole('textbox', { name: 'YAML editor' })
const render = (readOnly: boolean, handlers: Parameters<typeof renderWithSpar>[1]) =>
  renderWithSpar(<YamlEditor objRef={REF} serverRV="1" deleted={false} readOnly={readOnly} />, {
    Get: async () => obj('kind: ConfigMap\n'),
    ...handlers,
  })
/** Longer than the typing pause the check waits for. */
const pause = () => act(() => new Promise((r) => setTimeout(r, VALIDATE_DEBOUNCE_MS + 200)))
const problems = () => screen.findByRole('list', { name: 'Schema problems' }, { timeout: 4000 })

beforeEach(() => {
  editorLog.markers = {}
  editorLog.revealed = []
})

describe('YAML schema validation', () => {
  it('marks problems by line as the user types, shows the line, and leaves Save enabled', async () => {
    await render(false, { ValidateYAML: validate })
    fireEvent.change(await editor(), { target: { value: 'kind: ConfigMap\nbad: 1\n' } })

    const item = await screen.findByRole('button', { name: 'Line 2: unknown field "bad"' }, { timeout: 4000 })
    expect(editorLog.markers['spar-schema']).toEqual([
      { startLineNumber: 2, startColumn: 1, endLineNumber: 2, endColumn: 4, severity: 8, message: 'unknown field "bad"' },
    ])
    await userEvent.click(item)
    expect(editorLog.revealed).toEqual([2])
    expect(screen.getByRole('button', { name: /Save/ })).toBeEnabled()

    // Fixing it clears the markers.
    fireEvent.change(await editor(), { target: { value: 'kind: ConfigMap\nok: 1\n' } })
    await waitFor(() => expect(editorLog.markers['spar-schema']).toEqual([]), { timeout: 4000 })
    expect(screen.queryByRole('list', { name: 'Schema problems' })).toBeNull()
  })

  it('asks the cluster nothing until the YAML is edited, nor after a server reload', async () => {
    let yaml = 'kind: ConfigMap\nbad: 1\n'
    const { t, rerender, clusters, dock } = await render(false, { Get: async () => obj(yaml), ValidateYAML: validate })
    const asked = () => t.calls.filter((c) => c[0] === 'ValidateYAML')
    await editor()
    await pause()
    yaml = 'kind: ConfigMap\nbad: 2\n'
    rerender(
      <SparProvider transport={t} clusters={clusters} dock={dock}>
        <YamlEditor objRef={REF} serverRV="2" deleted={false} readOnly={false} />
      </SparProvider>,
    )
    await waitFor(async () => expect(await editor()).toHaveValue(yaml))
    await pause()
    expect(asked()).toEqual([])

    // Edited, then back to what was loaded: the report goes.
    fireEvent.change(await editor(), { target: { value: yaml + 'x: 1\n' } })
    await problems()
    fireEvent.change(await editor(), { target: { value: yaml } })
    expect(screen.queryByRole('list', { name: 'Schema problems' })).toBeNull()
    await pause()
    expect(asked()).toHaveLength(1)
  })

  it.each([
    ['the schema is unavailable', async () => ({ available: false, reason: 'no schema here', markers: [] }), 'no schema here'],
    ['the check fails', async () => Promise.reject(new Error('it broke')), 'it broke'],
  ])('does not block Save when %s', async (_name, handler, reason) => {
    await render(false, { ValidateYAML: handler })
    fireEvent.change(await editor(), { target: { value: 'kind: ConfigMap\nx: 1\n' } })
    expect(await screen.findByText(`Schema check unavailable: ${reason}`, {}, { timeout: 4000 })).toBeVisible()
    expect(screen.getByRole('button', { name: /Save/ })).toBeEnabled()
  })
})
