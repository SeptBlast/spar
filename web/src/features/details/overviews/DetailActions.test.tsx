import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { ObjectRef } from '@/transport/types'
import { DetailActions } from './DetailActions'
import { kubectlGetCommand, shellQuote } from './podFormat'

const POD: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'pods' }, namespace: 'ml-serving', name: 'web-0' }
const DEPLOY: ObjectRef = { cluster: 'c1', gvr: { group: 'apps', version: 'v1', resource: 'deployments' }, namespace: 'ml', name: 'api' }
const NODE: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'nodes' }, namespace: '', name: 'n1' }

let writeText: ReturnType<typeof vi.fn>
beforeEach(() => {
  writeText = vi.fn(async () => {})
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
})
afterEach(() => {
  Reflect.deleteProperty(navigator, 'clipboard')
})

function renderActions(ref: ObjectRef, opts: { readOnly?: boolean; deleted?: boolean } = {}) {
  const onEdit = vi.fn()
  const onDelete = vi.fn()
  const onLogs = vi.fn()
  const onShell = vi.fn()
  const r = renderWithSpar(
    <DetailActions
      objRef={ref}
      readOnly={!!opts.readOnly}
      deleted={!!opts.deleted}
      onEdit={onEdit}
      onDelete={onDelete}
      onLogs={onLogs}
      onShell={onShell}
    />,
    { ListClusters: async () => [clusterInfo('c1', { name: 'arn:aws:eks:ap-south-1:1:cluster/prod' })] },
  )
  return { r, onEdit, onDelete, onLogs, onShell }
}

describe('DetailActions', () => {
  it('actions disabled on read-only', async () => {
    await renderActions(POD, { readOnly: true }).r
    for (const name of ['Delete', 'Edit', 'Shell']) {
      const b = screen.getByRole('button', { name })
      expect(b).toBeDisabled()
      expect(b.closest('[title]')).toHaveAttribute('title', READ_ONLY_TOOLTIP)
    }
    // Copying never mutates: still available.
    expect(screen.getByRole('button', { name: 'Copy name' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Copy kubectl command' })).toBeEnabled()
  })

  it('Logs and Shell open the dock', async () => {
    const { r, onLogs, onShell } = renderActions(POD)
    await r
    await userEvent.click(screen.getByRole('button', { name: 'Logs' }))
    await userEvent.click(screen.getByRole('button', { name: 'Shell' }))
    expect(onLogs).toHaveBeenCalledOnce()
    expect(onShell).toHaveBeenCalledOnce()
  })

  it('Logs stays available on read-only; Shell does not', async () => {
    await renderActions(POD, { readOnly: true }).r
    expect(screen.getByRole('button', { name: 'Logs' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Shell' })).toBeDisabled()
  })

  it('Logs and Shell are for pods only', async () => {
    await renderActions(DEPLOY).r
    expect(screen.queryByRole('button', { name: 'Logs' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Shell' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Edit' })).toBeEnabled()
  })

  it('Edit and Delete call back', async () => {
    const { r, onEdit, onDelete } = renderActions(POD)
    await r
    await userEvent.click(screen.getByRole('button', { name: 'Edit' }))
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    expect(onEdit).toHaveBeenCalledOnce()
    expect(onDelete).toHaveBeenCalledOnce()
  })

  it('disables Edit and Delete for a deleted object', async () => {
    await renderActions(POD, { deleted: true }).r
    expect(screen.getByRole('button', { name: 'Edit' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Delete' })).toBeDisabled()
  })

  it('copies the name and a kubectl command with the context', async () => {
    await renderActions(POD).r
    await userEvent.click(screen.getByRole('button', { name: 'Copy name' }))
    await waitFor(() => expect(writeText).toHaveBeenLastCalledWith('web-0'))
    await userEvent.click(screen.getByRole('button', { name: 'Copy kubectl command' }))
    await waitFor(() =>
      expect(writeText).toHaveBeenLastCalledWith(
        "kubectl get pod web-0 -n ml-serving -o yaml --context 'arn:aws:eks:ap-south-1:1:cluster/prod'",
      ),
    )
    expect(await screen.findByRole('status')).toHaveTextContent('Copied')
  })

  it('reports a clipboard API that throws synchronously', async () => {
    writeText.mockImplementationOnce(() => {
      throw new Error('NotAllowedError')
    })
    await renderActions(POD).r
    await userEvent.click(screen.getByRole('button', { name: 'Copy name' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Copy failed')
  })

  it('falls back to the Wails clipboard when the clipboard API is missing', async () => {
    Reflect.deleteProperty(navigator, 'clipboard')
    const setText = vi.fn(async () => true)
    const w = window as unknown as { runtime?: unknown }
    w.runtime = { ClipboardSetText: setText }
    try {
      await renderActions(POD).r
      await userEvent.click(screen.getByRole('button', { name: 'Copy name' }))
      await waitFor(() => expect(setText).toHaveBeenCalledWith('web-0'))
      expect(await screen.findByRole('status')).toHaveTextContent('Copied name')
    } finally {
      delete w.runtime
    }
  })

  it('reports a failure with neither clipboard', async () => {
    Reflect.deleteProperty(navigator, 'clipboard')
    await renderActions(POD).r
    await userEvent.click(screen.getByRole('button', { name: 'Copy name' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Copy failed')
  })

  it('reports a clipboard failure', async () => {
    writeText.mockRejectedValueOnce(new Error('denied'))
    await renderActions(POD).r
    await userEvent.click(screen.getByRole('button', { name: 'Copy name' }))
    expect(await screen.findByRole('status')).toHaveTextContent('Copy failed')
  })

  it('quotes words zsh would expand', () => {
    expect(shellQuote('=ls')).toBe("'=ls'")
    expect(shellQuote('a=b')).toBe('a=b')
    expect(shellQuote('~/x')).toBe("'~/x'")
    expect(shellQuote('')).toBe("''")
  })
})

describe('kubectlGetCommand', () => {
  it('builds the command per kind and scope, quoting odd context names', () => {
    expect(kubectlGetCommand(POD, 'kind-dev')).toBe("kubectl get pod web-0 -n ml-serving -o yaml --context 'kind-dev'")
    expect(kubectlGetCommand(DEPLOY, '')).toBe('kubectl get deployments.apps api -n ml -o yaml')
    expect(kubectlGetCommand(NODE, 'my ctx')).toBe("kubectl get nodes n1 -o yaml --context 'my ctx'")
    expect(kubectlGetCommand(NODE, "it's")).toBe("kubectl get nodes n1 -o yaml --context 'it'\\''s'")
  })
})
