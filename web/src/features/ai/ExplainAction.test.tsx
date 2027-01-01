import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { DetailPanel } from '@/features/details/DetailPanel'
import { usePanes } from '@/state/panes'
import { editorLog } from '@/test/monacoMock'
import { renderWithSpar } from '@/test/spar'
import type { ObjectRef, Settings } from '@/transport/types'
import { useAIThreads } from './useAIThread'
import { yamlPathAt } from './yamlPath'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const REF: ObjectRef = { cluster: 'c1', gvr: { group: 'apps', version: 'v1', resource: 'deployments' }, namespace: 'default', name: 'web' }

const YAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  labels:
    app.kubernetes.io/name: web
spec:
  template:
    spec:
      containers:
      - name: a
        image: nginx
      - name: b
        resources: {limits: {cpu: "1"}}

`

describe('yamlPathAt', () => {
  const at = (needle: string, into = 0) => yamlPathAt(YAML, YAML.indexOf(needle) + into)
  it.each([
    ['apiVersion', 'apiVersion'],
    ['metadata', 'metadata'],
    ['app.kubernetes', 'metadata.labels["app.kubernetes.io/name"]'],
    ['containers', 'spec.template.spec.containers'],
    ['name: a', 'spec.template.spec.containers[0].name'],
    ['image', 'spec.template.spec.containers[0].image'],
    ['resources', 'spec.template.spec.containers[1].resources'],
    ['cpu', 'spec.template.spec.containers[1].resources.limits.cpu'],
  ])('at %s is %s', (needle, path) => expect(at(needle)).toBe(path))

  it('is the whole document where there is no field', () => {
    expect(yamlPathAt('', 0)).toBe('')
    expect(yamlPathAt('# only a comment\n', 3)).toBe('')
    expect(yamlPathAt('- a\n', 2)).toBe('[0]')
  })
})

describe('Explain from the YAML editor', () => {
  beforeEach(() => {
    useAIThreads.setState({ threads: {}, previewed: [] })
    editorLog.actions = {}
  })

  async function open() {
    let seq = 0
    const r = await renderWithSpar(<DetailPanel paneId="pane-1" />, {
      SubscribeObject: async () => 'o1',
      Get: async () => ({ ref: REF, yaml: YAML, resourceVersion: '5', kind: 'Deployment' }),
      ValidateYAML: async () => ({ available: true, reason: '', markers: [] }),
      GetSettings: async () => ({ ai: { providers: [{ name: 'p', kind: 'openaicompat', model: 'm' }], preview: 'never' } }) as Settings,
      StartAI: async () => `s${++seq}`,
      CloseSession: async () => {},
    })
    act(() => usePanes.getState().update('pane-1', { selection: REF }))
    await userEvent.click(await screen.findByRole('tab', { name: 'YAML' }))
    await screen.findByLabelText('YAML editor')
    await waitFor(() => expect(Object.keys(editorLog.actions)).toHaveLength(2))
    return r
  }
  const starts = (calls: unknown[][]) => calls.filter((c) => c[0] === 'StartAI').map((c) => c[1])
  const run = (id: string) => act(() => editorLog.actions[id].run(null))

  it('explains the selected field and the document, beside the editor and with unsaved edits kept', async () => {
    const { t } = await open()
    await userEvent.type(screen.getByLabelText('YAML editor'), 'x: 1')
    editorLog.cursor = { lineNumber: 11, column: 1 }
    await run('spar.explain-field')
    await waitFor(() => expect(starts(t.calls)).toEqual([{ feature: 'explain', object: REF, provider: 'p', text: 'spec.template.spec.containers[0].image' }]))
    const pane = screen.getByRole('region', { name: 'Explanation' })
    await act(() => t.emit({ type: 'session-data', sessionId: 's1', ai: { kind: 'text', text: 'The image to run.' } }))
    expect(within(pane).getByText('The image to run.')).toBeVisible()
    expect(screen.getByLabelText('YAML editor')).toHaveValue(`${YAML}x: 1`)

    await act(() => t.emit({ type: 'session-data', sessionId: 's1', ai: { kind: 'error', error: { code: 'forbidden', message: 'nope' } } }))
    await userEvent.click(within(pane).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(starts(t.calls)).toHaveLength(2))
    expect(starts(t.calls)[1]).toMatchObject({ feature: 'explain', text: 'spec.template.spec.containers[0].image' })

    await run('spar.explain-document')
    await waitFor(() => expect(starts(t.calls)).toHaveLength(3))
    expect(starts(t.calls)[2]).toMatchObject({ feature: 'explain', text: '' })

    // An explain has no answer card, so its code blocks are shown as they come.
    await act(() => t.emit({ type: 'session-data', sessionId: 's3', ai: { kind: 'text', text: 'Like ```json {}' } }))
    expect(screen.getByText('Like ```json {}')).toBeVisible()
    const closed = () => t.calls.filter((c) => c[0] === 'CloseSession').map((c) => c[1])
    expect(closed()).not.toContain('s3')
    await userEvent.click(screen.getByRole('button', { name: 'Close explanation' }))
    await waitFor(() => expect(closed()).toContain('s3'))
    expect(screen.queryByRole('region', { name: 'Explanation' })).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('tab', { name: 'AI' }))
    // Leaving a dirty editor still asks first.
    expect(screen.getByRole('alert')).toHaveTextContent('unsaved changes')
  })
})
