import { describe, expect, it } from 'vitest'
import { asksForNvidiaGpu, hasNvidiaGpu } from './nvidia'

describe('NVIDIA GPU resources', () => {
  it('counts whole GPUs and MIG profiles, not other accelerators or zero', () => {
    expect(hasNvidiaGpu({ 'nvidia.com/gpu': '1' })).toBe(true)
    expect(hasNvidiaGpu({ 'nvidia.com/mig-1g.10gb': '2' })).toBe(true)
    expect(hasNvidiaGpu({ 'nvidia.com/gpu.shared': '4' })).toBe(true)
    expect(hasNvidiaGpu({ 'amd.com/gpu': '1' })).toBe(false)
    expect(hasNvidiaGpu({ 'nvidia.com/gpu': '0' })).toBe(false)
    expect(hasNvidiaGpu(undefined)).toBe(false)
  })

  it('looks at requests and limits of containers and init containers', () => {
    const gpu = { 'nvidia.com/gpu': 1 }
    expect(asksForNvidiaGpu({ containers: [{ resources: { limits: gpu } }] })).toBe(true)
    expect(asksForNvidiaGpu({ initContainers: [{ resources: { requests: gpu } }] })).toBe(true)
    expect(asksForNvidiaGpu({ containers: [{ resources: { requests: { cpu: '1' } } }, {}] })).toBe(false)
  })
})
