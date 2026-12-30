import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { HelmObjectChange } from '@/transport/types'
import { ObjectChanges } from './ObjectChanges'

interface Model {
  text: string
  dispose: () => void
}
let disposed: string[] = []

// Like jsdom's stand-in, but mounted like Monaco: with models to dispose.
vi.mock('@/lib/monaco', () => ({
  DiffEditor: function DiffEditor(props: {
    original: string
    modified: string
    onMount?(editor: { getModel(): { original: Model; modified: Model } }): void
  }) {
    const { original, modified, onMount } = props
    useEffect(() => {
      // The previous test's deferred disposal may arrive during the next one.
      const into = disposed
      const model = (text: string): Model => ({ text, dispose: () => into.push(text) })
      const models = { original: model(original), modified: model(modified) }
      onMount?.({ getModel: () => models })
      // eslint-disable-next-line react-hooks/exhaustive-deps -- once, as the editor does
    }, [])
    return <pre data-testid="diff-modified">{modified}</pre>
  },
}))

const gateway = (apiVersion: string, tag: string, suffix = ''): HelmObjectChange => ({
  id: `${apiVersion.split('/')[0]}/Gateway/team/web${suffix}`,
  apiVersion,
  kind: 'Gateway',
  namespace: 'team',
  name: 'web',
  change: 'changed',
  current: `${tag} old`,
  new: `${tag} new`,
})
const changes = [gateway('gateway.networking.k8s.io/v1', 'k8s'), gateway('networking.istio.io/v1', 'istio')]

describe('ObjectChanges', () => {
  beforeEach(() => {
    disposed = []
  })

  it('tells objects of different API groups apart and disposes the models it leaves', async () => {
    const view = render(<ObjectChanges changes={changes} />)
    const [first, second] = screen.getAllByRole('button')
    expect(screen.getByTestId('diff-modified')).toHaveTextContent('k8s new')

    await userEvent.click(second)
    expect(screen.getByTestId('diff-modified')).toHaveTextContent('istio new')
    expect(second).toHaveAttribute('aria-pressed', 'true')
    expect(first).toHaveAttribute('aria-pressed', 'false')
    await vi.waitFor(() => expect(disposed).toEqual(['k8s old', 'k8s new']))

    view.unmount()
    await vi.waitFor(() => expect(disposed).toEqual(['k8s old', 'k8s new', 'istio old', 'istio new']))
  })

  it('shows the second of two documents with the same identity', async () => {
    const version = 'gateway.networking.k8s.io/v1'
    render(<ObjectChanges changes={[gateway(version, 'first'), gateway(version, 'second', '#1')]} />)
    const [first, second] = screen.getAllByRole('button')

    await userEvent.click(second)
    expect(screen.getByTestId('diff-modified')).toHaveTextContent('second new')
    expect(second).toHaveAttribute('aria-pressed', 'true')
    expect(first).toHaveAttribute('aria-pressed', 'false')
  })
})
