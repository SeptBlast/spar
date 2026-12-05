import { list, record, str, type Obj } from '@/features/details/fields'
import type { ObjectRef } from '@/transport/types'
import type { ContainerOption, OpenTarget } from './dockStore'

/**
 * podTarget builds what the dock opens for a Pod: every container, init
 * containers first (a restartPolicy Always init container is a sidecar),
 * and `container` (default: the first main container) selected.
 */
export function podTarget(ref: ObjectRef, pod: Obj | null | undefined, container?: string): OpenTarget {
  const spec = record(pod?.spec)
  const containers: ContainerOption[] = [
    ...list(spec.initContainers).map((c): ContainerOption => ({
      name: str(c.name),
      kind: str(c.restartPolicy) === 'Always' ? 'sidecar' : 'init',
    })),
    ...list(spec.containers).map((c): ContainerOption => ({ name: str(c.name), kind: 'main' })),
  ]
  const main = containers.find((c) => c.kind === 'main')?.name ?? containers[0]?.name ?? ''
  return { cluster: ref.cluster, namespace: ref.namespace, pod: ref.name, container: container ?? main, containers }
}
