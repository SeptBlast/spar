import { describe, expect, it, vi } from 'vitest'
import { SparError } from './transport'
import { createWailsTransport, type WailsWindow } from './wails'
import type { SparEvent } from './types'

function fakeWindow(app: Record<string, (...args: unknown[]) => Promise<unknown>>) {
  const handlers = new Set<(...data: unknown[]) => void>()
  const win: WailsWindow = {
    go: { wails: { App: app } },
    runtime: {
      EventsOn: (name: string, cb: (...data: unknown[]) => void) => {
        expect(name).toBe('spar:event')
        handlers.add(cb)
        return () => handlers.delete(cb)
      },
    },
  }
  return { win, fire: (ev: unknown) => handlers.forEach((h) => h(ev)), handlers }
}

describe('wails transport', () => {
  it('decodes a rejected JSON error string into SparError', async () => {
    const { win } = fakeWindow({
      ConnectCluster: () => Promise.reject('{"code":"conflict","message":"x"}'),
    })
    const t = createWailsTransport(win)
    const err = await t.call('ConnectCluster', 'c1').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(SparError)
    expect((err as SparError).code).toBe('conflict')
    expect((err as SparError).message).toBe('x')
  })

  it('maps a non-JSON rejection to code internal', async () => {
    const { win } = fakeWindow({ ConnectCluster: () => Promise.reject('boom') })
    const err = await createWailsTransport(win)
      .call('ConnectCluster', 'c1')
      .catch((e: unknown) => e)
    expect(err).toBeInstanceOf(SparError)
    expect((err as SparError).code).toBe('internal')
    expect((err as SparError).message).toBe('boom')
  })

  it('maps JSON with an unknown code to internal', async () => {
    const { win } = fakeWindow({
      ConnectCluster: () => Promise.reject('{"code":"weird","message":"m"}'),
    })
    const err = await createWailsTransport(win).call('ConnectCluster', 'c1').catch((e: unknown) => e)
    expect((err as SparError).code).toBe('internal')
  })

  it('passes arguments through and resolves results', async () => {
    const connect = vi.fn(() => Promise.resolve(undefined))
    const resize = vi.fn(() => Promise.resolve(undefined))
    const { win } = fakeWindow({ ConnectCluster: connect, SessionResize: resize })
    const t = createWailsTransport(win)
    await t.call('ConnectCluster', 'prod')
    await t.call('SessionResize', 's1', 80, 24)
    expect(connect).toHaveBeenCalledWith('prod')
    expect(resize).toHaveBeenCalledWith('s1', 80, 24)
  })

  it('binds the desktop-only diagnostics and update methods', async () => {
    const bound = {
      DiagnosticsInfo: vi.fn(() => Promise.resolve({ logDir: '/l' })),
      OpenLogsFolder: vi.fn(() => Promise.resolve(undefined)),
      AcknowledgeCrash: vi.fn(() => Promise.resolve(undefined)),
      CheckForUpdates: vi.fn(() => Promise.reject('{"code":"unreachable","message":"rate limited"}')),
    }
    const t = createWailsTransport(fakeWindow(bound).win)
    await expect(t.diagnosticsInfo()).resolves.toEqual({ logDir: '/l' })
    await t.openLogsFolder()
    await t.acknowledgeCrash()
    await expect(t.checkForUpdates()).rejects.toMatchObject({ code: 'unreachable' })
    for (const fn of Object.values(bound)) expect(fn).toHaveBeenCalledOnce()
  })

  it('rejects with internal when the binding is missing', async () => {
    const { win } = fakeWindow({})
    const err = await createWailsTransport(win).call('Debug').catch((e: unknown) => e)
    expect((err as SparError).code).toBe('internal')
  })

  it('delivers spar:event payloads and unsubscribes', () => {
    const { win, fire, handlers } = fakeWindow({})
    const t = createWailsTransport(win)
    const got: SparEvent[] = []
    const off = t.onEvent((e) => got.push(e))
    fire({ type: 'session-closed', sessionId: 's1' })
    expect(got).toEqual([{ type: 'session-closed', sessionId: 's1' }])
    off()
    expect(handlers.size).toBe(0)
  })
})

describe('wire types', () => {
  it('ObjectRef uses camelCase keys', () => {
    const ref: import('./types').ObjectRef = {
      cluster: 'c',
      gvr: { group: '', version: 'v1', resource: 'pods' },
      namespace: 'ns',
      name: 'p',
    }
    expect(Object.keys(ref)).toEqual(['cluster', 'gvr', 'namespace', 'name'])
  })
})
