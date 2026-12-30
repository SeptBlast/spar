import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createElement, useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { PROD_SECRET_TOOLTIP, READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import { confirmLeave, hasLeaveGuard } from '@/features/editor/leaveGuard'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import type { ClusterTags, GetOptions, ObjectRef } from '@/transport/types'
import { overviewFor } from './registry'

const ref = (resource: string): ObjectRef => ({ cluster: 'c1', gvr: { group: '', version: 'v1', resource }, namespace: 'ml', name: 'db' })
const SECRET = ref('secrets')
const CM = ref('configmaps')

// password: hunter2; blob: bytes ff 00.
const DATA: Record<string, string> = { password: 'aHVudGVyMg==', blob: '/wA=' }

function secretYaml(reveal: boolean): string {
  const lines = Object.entries(DATA).map(([k, v]) => `  ${k}: ${reveal ? v : '"***"'}`)
  return `kind: Secret\ntype: Opaque\ndata:\n${lines.join('\n')}\n`
}

const kobj = (yaml: string, resourceVersion: string) => ({ ref: SECRET, yaml, resourceVersion, kind: 'Secret' })

const secretHandlers: MemoryHandlers = {
  Get: async (_: ObjectRef, o: GetOptions) => kobj(secretYaml(o.revealSecret), '3'),
  SetDataKey: async () => kobj(secretYaml(false), '4'),
}

async function show(
  objRef: ObjectRef,
  object: Record<string, unknown>,
  handlers: MemoryHandlers = {},
  tags: Partial<ClusterTags> = {},
) {
  const Comp = overviewFor(objRef)!
  let update: (o: Record<string, unknown>) => void = () => {}
  // The live object, as the watch would move it on.
  function Live() {
    const [live, setLive] = useState(object)
    update = setLive
    return createElement(Comp, { paneId: 'pane-1', objRef, object: live, onSelect: () => {} })
  }
  const r = await renderWithSpar(createElement(Live), handlers)
  const retag = (next: Partial<ClusterTags>) =>
    act(() => r.t.emit({ type: 'cluster-state', cluster: clusterInfo('c1', { tags: { production: false, readOnly: false, ...next } }) }))
  retag(tags)
  const watch = (o: Record<string, unknown>) => act(async () => update(o))
  return { ...r, retag, watch }
}

/** A promise settled by the test. */
function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((a, b) => {
    resolve = a
    reject = b
  })
  return { promise, resolve, reject }
}

const secretAt = (resourceVersion: string) => ({ kind: 'Secret', metadata: { name: 'db', resourceVersion } })
const secretObject = secretAt('3')
const reveals = (calls: unknown[][]) => calls.filter((c) => c[0] === 'Get' && (c[2] as GetOptions).revealSecret)
const saves = (calls: unknown[][]) => calls.filter((c) => c[0] === 'SetDataKey')
const button = (name: string) => screen.getByRole('button', { name })

describe('KeyValueEditor on a Secret', () => {
  it('shows one value or all decoded, and drops them on Hide', async () => {
    const { t } = await show(SECRET, secretObject, secretHandlers)
    await screen.findByText('password')
    expect(reveals(t.calls)).toHaveLength(0)
    expect(screen.queryByText('hunter2')).toBeNull()

    await userEvent.click(button('Show password'))
    expect(await screen.findByText('hunter2')).toBeInTheDocument()
    expect(screen.queryByText('/wA=')).toBeNull()
    await userEvent.click(button('Hide password'))
    expect(screen.queryByText('hunter2')).toBeNull()

    await userEvent.click(button('Show values'))
    expect(await screen.findByText('hunter2')).toBeInTheDocument()
    expect(screen.getByText('/wA=')).toBeInTheDocument()
    expect(screen.getByText('binary, shown as base64')).toBeInTheDocument()
    await userEvent.click(button('Hide values'))
    expect(screen.queryByText('hunter2')).toBeNull()
    expect(screen.queryByText('/wA=')).toBeNull()
  })

  it('saves one key as base64 at the version it was read at', async () => {
    const { t } = await show(SECRET, secretObject, secretHandlers)
    await screen.findByText('password')
    expect(button('Edit password')).toBeDisabled()
    await userEvent.click(button('Show password'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    const box = screen.getByRole('textbox', { name: 'Value of password' })
    await userEvent.clear(box)
    await userEvent.type(box, 'né w')
    await userEvent.click(button('Save'))
    await waitFor(() => expect(screen.queryByRole('textbox')).toBeNull())
    expect(saves(t.calls)).toEqual([['SetDataKey', SECRET, 'password', 'bsOpIHc=', '3']])
    expect(screen.getByText('né w')).toBeInTheDocument()
    // The next edit builds on the saved version.
    await userEvent.click(button('Edit password'))
    await userEvent.click(button('Save'))
    await waitFor(() => expect(saves(t.calls)).toHaveLength(2))
    expect(saves(t.calls)[1]).toEqual(['SetDataKey', SECRET, 'password', 'bsOpIHc=', '4'])
  })

  it('edits a binary value as base64 and refuses text that is not', async () => {
    const { t } = await show(SECRET, secretObject, secretHandlers)
    await screen.findByText('blob')
    await userEvent.click(button('Show blob'))
    await screen.findByText('/wA=')
    await userEvent.click(button('Edit blob'))
    const box = screen.getByRole('textbox', { name: 'Value of blob (base64)' })
    await userEvent.clear(box)
    await userEvent.type(box, 'not base64!')
    expect(screen.getByText('Not valid base64')).toBeInTheDocument()
    expect(button('Save')).toBeDisabled()
    await userEvent.clear(box)
    await userEvent.type(box, 'AP8=')
    await userEvent.click(button('Save'))
    await waitFor(() => expect(saves(t.calls)).toEqual([['SetDataKey', SECRET, 'blob', 'AP8=', '3']]))
  })

  it('reports a conflict, keeps what was typed and drops the stale values', async () => {
    await show(SECRET, secretObject, {
      ...secretHandlers,
      SetDataKey: async () => {
        throw JSON.stringify({ code: 'conflict', message: 'the object changed' })
      },
    })
    await screen.findByText('password')
    await userEvent.click(button('Show values'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    await userEvent.type(screen.getByRole('textbox'), '!')
    await userEvent.click(button('Save'))
    expect(await screen.findByRole('alert')).toHaveTextContent('nothing was saved')
    expect(screen.getByRole('textbox')).toHaveValue('hunter2!')
    expect(screen.queryByText('/wA=')).toBeNull()
  })

  it('drops revealed values and the draft when the cluster turns production', async () => {
    const { retag } = await show(SECRET, secretObject, secretHandlers)
    await screen.findByText('password')
    await userEvent.click(button('Show values'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    retag({ production: true })
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(screen.queryByDisplayValue('hunter2')).toBeNull()
    // Lifting the tag does not bring them back.
    retag({})
    expect(screen.queryByText('hunter2')).toBeNull()
    expect(screen.queryByText('/wA=')).toBeNull()
  })

  it('ignores a reveal that answers after the cluster turned read-only', async () => {
    let answer = () => {}
    const { retag } = await show(SECRET, secretObject, {
      Get: (_: ObjectRef, o: GetOptions) =>
        o.revealSecret
          ? new Promise((resolve) => (answer = () => resolve(kobj(secretYaml(true), '3'))))
          : Promise.resolve(kobj(secretYaml(false), '3')),
    })
    await screen.findByText('password')
    await userEvent.click(button('Show values'))
    retag({ readOnly: true })
    await act(async () => answer())
    retag({})
    expect(screen.queryByText('hunter2')).toBeNull()
  })

  it('disables Show and Edit on production, with the reason', async () => {
    const { t } = await show(SECRET, secretObject, secretHandlers, { production: true })
    await screen.findByText('password')
    for (const name of ['Show values', 'Show password', 'Edit password']) {
      expect(button(name)).toBeDisabled()
      expect(button(name).parentElement).toHaveAttribute('title', PROD_SECRET_TOOLTIP)
    }
    expect(reveals(t.calls)).toHaveLength(0)
  })

  it('disables Show and Edit on a read-only cluster', async () => {
    await show(SECRET, secretObject, secretHandlers, { readOnly: true })
    await screen.findByText('password')
    for (const name of ['Show values', 'Show password', 'Edit password']) {
      expect(button(name)).toBeDisabled()
      expect(button(name).parentElement).toHaveAttribute('title', READ_ONLY_TOOLTIP)
    }
  })
  it('drops revealed values when the Secret changes', async () => {
    const { watch } = await show(SECRET, secretObject, secretHandlers)
    await screen.findByText('password')
    await userEvent.click(button('Show values'))
    await screen.findByText('hunter2')
    await watch(secretAt('5'))
    expect(screen.queryByText('hunter2')).toBeNull()
    expect(screen.queryByText('/wA=')).toBeNull()
  })

  it('keeps the values when the watch delivers its own save, even before the reply', async () => {
    const reply = deferred<ReturnType<typeof kobj>>()
    const { watch } = await show(SECRET, secretObject, { ...secretHandlers, SetDataKey: () => reply.promise })
    await screen.findByText('password')
    await userEvent.click(button('Show values'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    await userEvent.type(screen.getByRole('textbox'), '2')
    await userEvent.click(button('Save'))
    await watch(secretAt('4'))
    await act(async () => reply.resolve(kobj(secretYaml(false), '4')))
    expect(screen.getByText('hunter22')).toBeInTheDocument()
    expect(screen.getByText('/wA=')).toBeInTheDocument()
  })

  it('reports a failed save after the values were hidden', async () => {
    const reply = deferred<never>()
    await show(SECRET, secretObject, { ...secretHandlers, SetDataKey: () => reply.promise })
    await screen.findByText('password')
    await userEvent.click(button('Show values'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    await userEvent.type(screen.getByRole('textbox'), '2')
    await userEvent.click(button('Save'))
    // The text cannot change under the save.
    expect(screen.getByRole('textbox')).toHaveAttribute('readonly')
    await userEvent.click(button('Hide values'))
    await act(async () => reply.reject(JSON.stringify({ code: 'forbidden', message: 'not allowed' })))
    expect(screen.getByRole('alert')).toHaveTextContent('not allowed')
  })

  it('closes the draft when the save lands after another value was hidden, and hidden values stay hidden', async () => {
    const reply = deferred<ReturnType<typeof kobj>>()
    await show(SECRET, secretObject, { ...secretHandlers, SetDataKey: () => reply.promise })
    await screen.findByText('password')
    await userEvent.click(button('Show values'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    await userEvent.type(screen.getByRole('textbox'), '2')
    await userEvent.click(button('Save'))
    await userEvent.click(button('Hide blob'))
    await act(async () => reply.resolve(kobj(secretYaml(false), '4')))
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(screen.getByText('hunter22')).toBeInTheDocument()
    expect(screen.queryByText('/wA=')).toBeNull()
  })

  it('does not bring a hidden value back when its save lands', async () => {
    const reply = deferred<ReturnType<typeof kobj>>()
    await show(SECRET, secretObject, { ...secretHandlers, SetDataKey: () => reply.promise })
    await screen.findByText('password')
    await userEvent.click(button('Show values'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    await userEvent.type(screen.getByRole('textbox'), '2')
    await userEvent.click(button('Save'))
    await userEvent.click(button('Hide values'))
    await act(async () => reply.resolve(kobj(secretYaml(false), '4')))
    expect(screen.queryByText(/hunter2/)).toBeNull()
  })

  it('asks before leaving an edited value', async () => {
    await show(SECRET, secretObject, secretHandlers)
    await screen.findByText('password')
    await userEvent.click(button('Show password'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    expect(hasLeaveGuard()).toBe(false)
    await userEvent.type(screen.getByRole('textbox'), '2')
    let left = false
    const leave = () => act(() => confirmLeave(() => (left = true)))
    leave()
    expect(screen.getByRole('alert')).toHaveTextContent('unsaved changes')
    await userEvent.click(button('Keep editing'))
    expect(left).toBe(false)
    expect(screen.getByRole('textbox')).toHaveValue('hunter22')
    leave()
    await userEvent.click(button('Discard changes'))
    expect(left).toBe(true)
    expect(screen.queryByRole('textbox')).toBeNull()
    expect(hasLeaveGuard()).toBe(false)
  })

  it('puts the leave prompt and a save error beside the edited key, scrolled into view', async () => {
    const scrolled: Element[] = []
    const scroll = vi.fn(function (this: Element) {
      scrolled.push(this)
    })
    Element.prototype.scrollIntoView = scroll
    try {
      await show(SECRET, secretObject, {
        ...secretHandlers,
        SetDataKey: async () => {
          throw JSON.stringify({ code: 'forbidden', message: 'not allowed' })
        },
      })
      await screen.findByText('password')
      await userEvent.click(button('Show password'))
      await screen.findByText('hunter2')
      await userEvent.click(button('Edit password'))
      await userEvent.type(screen.getByRole('textbox'), '2')
      const row = screen.getByRole('textbox').closest('li')!
      act(() => confirmLeave(() => {}))
      const prompt = screen.getByRole('alert')
      expect(row).toContainElement(prompt)
      expect(scrolled).toContain(prompt)
      await userEvent.click(button('Keep editing'))
      await userEvent.click(button('Save'))
      const failure = await screen.findByRole('alert')
      expect(failure).toHaveTextContent('not allowed')
      expect(row).toContainElement(failure)
      expect(scrolled).toContain(failure)
    } finally {
      delete (Element.prototype as Partial<Element>).scrollIntoView
    }
  })

  it('keeps the draft of a key deleted on the server, also when no key is left', async () => {
    let yaml = secretYaml(false)
    const { watch } = await show(SECRET, secretObject, {
      Get: async (_: ObjectRef, o: GetOptions) => kobj(o.revealSecret ? secretYaml(true) : yaml, '3'),
    })
    await screen.findByText('password')
    await userEvent.click(button('Show password'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    await userEvent.type(screen.getByRole('textbox'), '2')
    yaml = 'kind: Secret\ndata: {}\n'
    await watch(secretAt('4'))
    expect(await screen.findByText('No keys')).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'Value of password' })).toHaveValue('hunter22')
    expect(screen.getByText('removed from the object')).toBeInTheDocument()
    await userEvent.click(button('Cancel'))
    expect(screen.queryByText('password')).toBeNull()
  })

  it('keeps the keys and the draft when a reload fails', async () => {
    let fail = false
    const { watch } = await show(SECRET, secretObject, {
      Get: async (_: ObjectRef, o: GetOptions) => {
        if (fail) throw JSON.stringify({ code: 'unreachable', message: 'timed out' })
        return kobj(secretYaml(o.revealSecret), '3')
      },
    })
    await screen.findByText('password')
    await userEvent.click(button('Show password'))
    await screen.findByText('hunter2')
    await userEvent.click(button('Edit password'))
    await userEvent.type(screen.getByRole('textbox'), '2')
    fail = true
    await watch(secretAt('4'))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not load the keys: timed out')
    expect(screen.getByRole('textbox')).toHaveValue('hunter22')
    expect(screen.getByText('blob')).toBeInTheDocument()
  })

  it('handles keys named like object members', async () => {
    const names = ['constructor', 'toString', '__proto__']
    const yaml = (v: string) => `kind: Secret\ndata:\n${names.map((n) => `  ${n}: ${v}`).join('\n')}\n`
    await show(SECRET, secretObject, {
      Get: async (_: ObjectRef, o: GetOptions) => kobj(yaml(o.revealSecret ? 'aHVudGVyMg==' : '"***"'), '3'),
    })
    await screen.findByText('constructor')
    expect(screen.getAllByLabelText('Hidden value')).toHaveLength(3)
    await userEvent.click(button('Show __proto__'))
    expect(await screen.findByText('hunter2')).toBeInTheDocument()
    await userEvent.click(button('Show values'))
    await waitFor(() => expect(screen.getAllByText('hunter2')).toHaveLength(3))
  })
})

describe('KeyValueEditor on a ConfigMap', () => {
  const object = {
    kind: 'ConfigMap',
    metadata: { name: 'db', resourceVersion: '9' },
    data: { LOG_LEVEL: 'debug', 'script.sh': 'a\r\nb' },
    binaryData: { logo: 'AAAA' },
  }
  const handlers: MemoryHandlers = { SetDataKey: async () => ({ ref: CM, yaml: '', resourceVersion: '10', kind: 'ConfigMap' }) }

  it('saves one key, also on production, and keeps binary keys read-only', async () => {
    const { t } = await show(CM, object, handlers, { production: true })
    expect(screen.getByText('binary, about 3 bytes (read-only)')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Edit logo' })).toBeNull()
    await userEvent.click(button('Edit LOG_LEVEL'))
    await userEvent.clear(screen.getByRole('textbox'))
    await userEvent.type(screen.getByRole('textbox'), 'info')
    await userEvent.click(button('Save'))
    await waitFor(() => expect(saves(t.calls)).toEqual([['SetDataKey', CM, 'LOG_LEVEL', 'info', '9']]))
  })

  it('edits keys named like object members', async () => {
    const data = { constructor: 'a', toString: 'b', ['__proto__']: 'c' }
    const { t } = await show(CM, { ...object, data }, handlers)
    for (const k of Object.keys(data)) expect(button(`Edit ${k}`)).toBeEnabled()
    await userEvent.click(button('Edit __proto__'))
    expect(screen.getByRole('textbox')).toHaveValue('c')
    await userEvent.click(button('Save'))
    await waitFor(() => expect(saves(t.calls)).toEqual([['SetDataKey', CM, '__proto__', 'c', '9']]))
  })

  it('edits from what it saved until the watch catches up', async () => {
    const { t, watch } = await show(CM, object, handlers)
    const set = async (text: string) => {
      await userEvent.click(button('Edit LOG_LEVEL'))
      await userEvent.clear(screen.getByRole('textbox'))
      await userEvent.type(screen.getByRole('textbox'), text)
      await userEvent.click(button('Save'))
      await waitFor(() => expect(screen.queryByRole('textbox')).toBeNull())
    }
    await set('info')
    expect(screen.getByText('info')).toBeInTheDocument()
    await userEvent.click(button('Edit LOG_LEVEL'))
    expect(screen.getByRole('textbox')).toHaveValue('info')
    await userEvent.click(button('Save'))
    await waitFor(() => expect(saves(t.calls)[1]).toEqual(['SetDataKey', CM, 'LOG_LEVEL', 'info', '10']))
    // Someone else's change then wins over what was saved here.
    await watch({ ...object, metadata: { name: 'db', resourceVersion: '12' }, data: { LOG_LEVEL: 'warn' } })
    expect(screen.getByText('warn')).toBeInTheDocument()
  })

  it('keeps CRLF line endings', async () => {
    const { t } = await show(CM, object, handlers)
    await userEvent.click(button('Edit script.sh'))
    await userEvent.type(screen.getByRole('textbox'), 'c')
    await userEvent.click(button('Save'))
    await waitFor(() => expect(saves(t.calls)[0]?.[3]).toBe('a\r\nbc'))
  })

  it('cannot be edited on a read-only cluster', async () => {
    const { retag } = await show(CM, object, handlers, { readOnly: true })
    expect(button('Edit LOG_LEVEL')).toBeDisabled()
    retag({})
    expect(button('Edit LOG_LEVEL')).toBeEnabled()
  })

  it('an immutable ConfigMap cannot be edited', async () => {
    await show(CM, { ...object, immutable: true }, handlers)
    expect(button('Edit LOG_LEVEL')).toBeDisabled()
  })
})
