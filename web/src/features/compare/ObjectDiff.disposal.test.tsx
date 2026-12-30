import { fireEvent, screen, waitFor } from '@testing-library/react'
import { useEffect } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { ObjectRef } from '@/transport/types'
import { ObjectDiff } from './ObjectDiff'

const log = vi.hoisted(() => [] as string[])

// Stands in for @monaco-editor/react: on unmount it disposes the models
// before the widget unless told to keep them.
vi.mock('@/lib/monaco', () => ({
  DiffEditor: (props: {
    keepCurrentOriginalModel?: boolean
    keepCurrentModifiedModel?: boolean
    onMount?(editor: unknown): void
  }) => {
    useEffect(() => {
      const model = (name: string) => ({ dispose: () => log.push(name) })
      const original = model('original')
      const modified = model('modified')
      props.onMount?.({ getModel: () => ({ original, modified }) })
      return () => {
        if (!props.keepCurrentOriginalModel) original.dispose()
        if (!props.keepCurrentModifiedModel) modified.dispose()
        log.push('widget')
      }
      // eslint-disable-next-line react-hooks/exhaustive-deps -- mount once, like the real one
    }, [])
    return <div data-testid="diff-editor" />
  },
}))

const WEB: ObjectRef = { cluster: 'c1', gvr: { group: 'apps', version: 'v1', resource: 'deployments' }, namespace: 'ml', name: 'web' }

describe('ObjectDiff models', () => {
  it('disposes them after the widget, also when only the editor goes away', async () => {
    await renderWithSpar(<ObjectDiff left={WEB} onOpenChange={() => {}} />, {
      ListClusters: async () => [clusterInfo('c1', { state: 'ready' }), clusterInfo('c2', { state: 'ready' })],
      Get: async () => ({ yaml: 'kind: Deployment\n' }) as never,
    })
    await screen.findByTestId('diff-editor')
    // Clearing the name unmounts the editor while the dialog stays open.
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: '' } })
    await waitFor(() => expect(log).toEqual(['widget', 'original', 'modified']))
  })
})
