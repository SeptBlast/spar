import { describe, expect, it } from 'vitest'
import { normalizeForDiff } from './normalize'

const YAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: ml
  uid: 1234
  resourceVersion: "99"
  generation: 7
  creationTimestamp: "2026-01-01T00:00:00Z"
  selfLink: /apis/apps/v1/namespaces/ml/deployments/web
  managedFields:
  - manager: kubectl
  annotations:
    kubectl.kubernetes.io/last-applied-configuration: '{"big":"json"}'
    team: ml
  labels:
    zeta: "1"
    alpha: "2"
spec:
  replicas: 3
status:
  readyReplicas: 3
`

describe('normalizeForDiff', () => {
  it('normalizeForDiff strips volatile fields and sorts keys', () => {
    const out = normalizeForDiff(YAML)
    for (const gone of ['uid', 'resourceVersion', 'generation', 'creationTimestamp', 'selfLink', 'managedFields', 'last-applied', 'status', 'readyReplicas']) {
      expect(out).not.toContain(gone)
    }
    expect(out).toBe(`apiVersion: apps/v1
kind: Deployment
metadata:
  annotations:
    team: ml
  labels:
    alpha: "2"
    zeta: "1"
  name: web
  namespace: ml
spec:
  replicas: 3
`)
  })

  it('drops annotations left empty and keeps unparseable text as is', () => {
    const out = normalizeForDiff(`metadata:\n  annotations:\n    kubectl.kubernetes.io/last-applied-configuration: x\n  name: a\n`)
    expect(out).toBe('metadata:\n  name: a\n')
    expect(normalizeForDiff('a: [')).toBe('a: [')
  })
})
