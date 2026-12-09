import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { parse } from 'yaml'
import { describe, expect, it } from 'vitest'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { ObjectRef } from '@/transport/types'
import { decodeSecret, encodeSecret, KeyValueEditor } from './KeyValueEditor'

const SECRET: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'secrets' }, namespace: 'ml', name: 'db' }
const CM: ObjectRef = { ...SECRET, gvr: { group: '', version: 'v1', resource: 'configmaps' }, name: 'cfg' }

describe('KeyValueEditor', () => {
  it('base64 helpers round-trip UTF-8 and flag binary', () => {
    expect(decodeSecret(encodeSecret('pässwörd'))).toBe('pässwörd')
    expect(decodeSecret(btoa('\xff\xfe'))).toBeNull()
  })

  it('shows Secret values on demand and saves an edited key with the resourceVersion', async () => {
    const applied: [string, string][] = []
    const asked: unknown[] = []
    await renderWithSpar(<KeyValueEditor objRef={SECRET} secret keys={['password']} />, {
      Get: async (_r, opts) => {
        asked.push(opts)
        return { yaml: `kind: Secret\nmetadata:\n  name: db\ndata:\n  password: ${encodeSecret('hunter2')}\n`, resourceVersion: '7' } as never
      },
      Apply: async (_r, yaml, rv) => {
        applied.push([yaml, rv])
        return null
      },
    })
    expect(screen.getByLabelText('Hidden value')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Edit password' })).toBeDisabled()
    await userEvent.click(screen.getByRole('button', { name: /Show values/ }))
    expect(await screen.findByText('hunter2')).toBeInTheDocument()
    expect(asked).toEqual([{ revealSecret: true }])

    await userEvent.click(screen.getByRole('button', { name: 'Edit password' }))
    const box = screen.getByRole('textbox', { name: 'Value of password' })
    await userEvent.clear(box)
    await userEvent.type(box, 's3cret')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(applied).toHaveLength(1))
    expect(applied[0][1]).toBe('7')
    expect(parse(applied[0][0]).data.password).toBe(encodeSecret('s3cret'))
    expect(await screen.findByText('s3cret')).toBeInTheDocument()
  })

  it('never reveals or edits Secret values on a production cluster', async () => {
    const { t } = await renderWithSpar(<KeyValueEditor objRef={SECRET} secret keys={['password']} />, {
      ListClusters: async () => [clusterInfo('c1', { tags: { production: true, readOnly: false } })],
    })
    expect(screen.getByRole('button', { name: /Show values/ })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Edit password' })).toBeDisabled()
    expect(screen.getByText('Secret values are hidden on production clusters.')).toBeInTheDocument()
    expect(t.calls.some((c) => c[0] === 'Get')).toBe(false)
  })

  it('edits a ConfigMap key in place', async () => {
    const applied: string[] = []
    await renderWithSpar(<KeyValueEditor objRef={CM} secret={false} keys={['mode']} values={{ mode: 'fast' }} />, {
      Get: async () => ({ yaml: 'kind: ConfigMap\nmetadata:\n  name: cfg\ndata:\n  mode: fast\n  other: keep\n', resourceVersion: '3' }) as never,
      Apply: async (_r, yaml) => {
        applied.push(yaml)
        return null
      },
    })
    expect(screen.getByText('fast')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Edit mode' }))
    const box = screen.getByRole('textbox', { name: 'Value of mode' })
    await userEvent.clear(box)
    await userEvent.type(box, 'safe')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(applied).toHaveLength(1))
    expect(parse(applied[0]).data).toEqual({ mode: 'safe', other: 'keep' })
  })
})
