import { isAccelerator } from '@/lib/accelerators'
import type { Row } from '@/transport/types'

const obj = (v: unknown): Record<string, unknown> => (v && typeof v === 'object' ? (v as Record<string, unknown>) : {})

/**
 * Whether a resource list names an NVIDIA GPU, which is what DCGM reports on:
 * whole, a MIG slice, or a time-sliced replica (nvidia.com/gpu.shared).
 */
export function hasNvidiaGpu(resources: unknown): boolean {
  return Object.entries(obj(resources)).some(([k, v]) => (k === 'nvidia.com/gpu.shared' || (k.startsWith('nvidia.com/') && isAccelerator(k))) && Number(v) > 0)
}

/** Whether a container of the pod spec requests, or is limited to, an NVIDIA GPU. */
export function asksForNvidiaGpu(spec: unknown): boolean {
  const { containers, initContainers } = obj(spec)
  return [containers, initContainers]
    .flatMap((list) => (Array.isArray(list) ? list : []))
    .some((c) => {
      const { requests, limits } = obj(obj(c).resources)
      return hasNvidiaGpu(requests) || hasNvidiaGpu(limits)
    })
}

/**
 * Whether a Node row has NVIDIA GPUs. Time-sliced nodes may have no
 * accelerator resource Spar knows, only GPU Feature Discovery's labels.
 */
export function isNvidiaNode({ accelerator, labels }: Pick<Row, 'accelerator' | 'labels'>): boolean {
  return !!accelerator?.resource.startsWith('nvidia.com/') || labels?.['nvidia.com/gpu.present'] === 'true'
}
