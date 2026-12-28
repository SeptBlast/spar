import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { DetailPanel } from '@/features/details/DetailPanel'
import { usePanes } from '@/state/panes'
import { renderWithSpar } from '@/test/spar'
import type { MemoryHandlers, MemoryTransport } from '@/transport/memory'
import type { KubeObject, ObjectRef } from '@/transport/types'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const CMS = { group: '', version: 'v1', resource: 'configmaps' }
const ref = (name: string): ObjectRef => ({ cluster: 'c1', gvr: CMS, namespace: 'default', name })
const kobj = (r: ObjectRef, yaml: string, rv: string): KubeObject => ({ ref: r, yaml, resourceVersion: rv, kind: 'ConfigMap' })
const liveMap = (name: string, rv: string) => ({
  apiVersion: 'v1',
  kind: 'ConfigMap',
  metadata: { name, namespace: 'default', resourceVersion: rv },
})

/** A detail panel on ConfigMap "a" with its YAML tab open. */
async function openEditor(over: MemoryHandlers = {}) {
  let t!: MemoryTransport
  let seq = 0
  const r = await renderWithSpar(<DetailPanel paneId="pane-1" />, {
    SubscribeObject: async (target) => {
      const id = `obj-${++seq}`
      t.emit({ type: 'object', subId: id, object: liveMap(target.name, '5') })
      return id
    },
    Get: async (target) => kobj(target, `name: ${target.name}\n`, '5'),
    Events: async () => [],
    ...over,
  })
  t = r.t
  act(() => usePanes.getState().update('pane-1', { gvr: CMS, selection: ref('a') }))
  await userEvent.click(await screen.findByRole('tab', { name: 'YAML' }))
  const editor = await screen.findByRole('textbox', { name: 'YAML editor' })
  return { ...r, editor, serverChange: (rv: string) => act(() => t.emit({ type: 'object', subId: `obj-${seq}`, object: liveMap('a', rv) })) }
}

const pane = () => usePanes.getState().panes[0]
const prompt = () => screen.queryByText('The YAML has unsaved changes.')

describe('leaving a dirty YAML editor', () => {
  it.each([
    ['another row', () => usePanes.getState().update('pane-1', { selection: ref('b') })],
    ['closing the details', () => usePanes.getState().update('pane-1', { selection: null })],
    ['collapsing the panel', () => usePanes.getState().setDetailOpen(false)],
    ['another pane', () => void usePanes.getState().split('pane-1', 'h')],
  ])('asks before %s', async (_name, leave) => {
    const { editor } = await openEditor()
    await userEvent.type(editor, 'x')
    act(leave)
    expect(prompt()).toBeInTheDocument()
    expect(pane().selection).toEqual(ref('a'))
    expect(usePanes.getState().panes).toHaveLength(1)

    await userEvent.click(screen.getByRole('button', { name: 'Keep editing' }))
    expect(prompt()).toBeNull()
    expect(editor).toHaveValue('name: a\nx')
  })

  it('leaves once the user discards', async () => {
    const { editor } = await openEditor()
    await userEvent.type(editor, 'x')
    act(() => usePanes.getState().update('pane-1', { selection: ref('b') }))
    await userEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
    expect(pane().selection).toEqual(ref('b'))
    expect(prompt()).toBeNull()
  })

  it('asks before switching tabs', async () => {
    const { editor } = await openEditor()
    await userEvent.type(editor, 'x')
    await userEvent.click(screen.getByRole('tab', { name: 'Events' }))
    expect(screen.getByRole('tab', { name: 'YAML' })).toHaveAttribute('aria-selected', 'true')
    await userEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
    expect(screen.getByRole('tab', { name: 'Events' })).toHaveAttribute('aria-selected', 'true')
    await userEvent.click(screen.getByRole('tab', { name: 'YAML' }))
    expect(editor).toHaveValue('name: a\n')
  })

  it('does not ask when there is nothing to lose', async () => {
    await openEditor()
    act(() => usePanes.getState().update('pane-1', { selection: ref('b') }))
    expect(pane().selection).toEqual(ref('b'))
    expect(prompt()).toBeNull()
  })
})

describe('YAML editor requests in flight', () => {
  it('is read-only while saving', async () => {
    let finish!: (o: KubeObject) => void
    const { editor } = await openEditor({ Apply: () => new Promise<KubeObject>((resolve) => (finish = resolve)) })
    await userEvent.type(editor, 'x')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(editor).toHaveAttribute('readonly')
    await act(async () => finish(kobj(ref('a'), 'name: saved\n', '6')))
    expect(editor).toHaveValue('name: saved\n')
    expect(editor).not.toHaveAttribute('readonly')
  })

  it('keeps text typed while an automatic reload was in flight', async () => {
    let finish!: (o: KubeObject) => void
    let held = false
    const { editor, serverChange, t } = await openEditor({
      Get: (target) =>
        held
          ? new Promise<KubeObject>((resolve) => (finish = resolve))
          : Promise.resolve(kobj(target, 'name: a\n', '5')),
    })
    await waitFor(() => expect(editor).toHaveValue('name: a\n'))
    held = true
    serverChange('6')
    await waitFor(() => expect(t.calls.filter((c) => c[0] === 'Get')).toHaveLength(2))
    await userEvent.type(editor, 'x')
    await act(async () => finish(kobj(ref('a'), 'name: theirs\n', '6')))
    expect(editor).toHaveValue('name: a\nx')
    expect(screen.getByText('Changed on server')).toBeInTheDocument()
  })
})
