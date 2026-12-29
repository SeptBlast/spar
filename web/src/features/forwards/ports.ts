import { list, num, record, str } from '@/features/details/fields'

export interface PortChoice {
  /** What the backend is asked for: the port's name, else its number. */
  value: string
  label: string
}

/** podPorts lists the TCP ports the containers (and sidecars) of a pod declare. */
export function podPorts(pod: Record<string, unknown>): PortChoice[] {
  const spec = record(pod.spec)
  const sidecars = list(spec.initContainers).filter((c) => c.restartPolicy === 'Always')
  return [...list(spec.containers), ...sidecars].flatMap((c) =>
    list(c.ports)
      .filter((p) => str(p.protocol || 'TCP') === 'TCP')
      .map((p) => {
        const name = str(p.name)
        const number = num(p.containerPort, 0)
        return {
          value: name || String(number),
          label: `${str(c.name)}: ${name ? `${name} ` : ''}${number}`,
        }
      }),
  )
}

/** servicePorts lists a Service's TCP ports with their target ports. */
export function servicePorts(service: Record<string, unknown>): PortChoice[] {
  return list(record(service.spec).ports)
    .filter((p) => str(p.protocol || 'TCP') === 'TCP')
    .map((p) => {
      const name = str(p.name)
      const number = num(p.port, 0)
      return {
        value: name || String(number),
        label: `${name ? `${name} ` : ''}${number} → ${str(p.targetPort ?? number)}`,
      }
    })
}
