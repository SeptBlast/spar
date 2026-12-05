import { describe, expect, it } from 'vitest'
import { podTarget } from './podTarget'

const REF = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'pods' }, namespace: 'ml', name: 'web-0' }
const POD = {
  spec: {
    initContainers: [{ name: 'init-db' }, { name: 'proxy', restartPolicy: 'Always' }],
    containers: [{ name: 'app' }, { name: 'metrics' }],
  },
}

describe('podTarget', () => {
  it('lists init, sidecar and main containers and defaults to the first main one', () => {
    expect(podTarget(REF, POD)).toEqual({
      cluster: 'c1',
      namespace: 'ml',
      pod: 'web-0',
      container: 'app',
      containers: [
        { name: 'init-db', kind: 'init' },
        { name: 'proxy', kind: 'sidecar' },
        { name: 'app', kind: 'main' },
        { name: 'metrics', kind: 'main' },
      ],
    })
    expect(podTarget(REF, POD, 'proxy').container).toBe('proxy')
    expect(podTarget(REF, null).container).toBe('')
  })
})
