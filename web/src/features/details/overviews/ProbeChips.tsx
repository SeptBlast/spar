import { num, type Obj } from '../fields'
import { probeHandler } from './podFormat'
import { Chip } from './PropertiesTable'

/**
 * ProbeChips shows one probe as chips (spec §6.6): the handler (an exec
 * command is cut at 80 characters, the full command in the tooltip), then
 * delay, timeout, period, success and failure thresholds, with the
 * Kubernetes defaults for absent fields.
 */
export function ProbeChips({ name, probe }: { name: string; probe: Obj }) {
  const handler = probeHandler(probe)
  const chips = [
    `delay ${num(probe.initialDelaySeconds, 0)}s`,
    `timeout ${num(probe.timeoutSeconds, 1)}s`,
    `period ${num(probe.periodSeconds, 10)}s`,
    `success ${num(probe.successThreshold, 1)}`,
    `failure ${num(probe.failureThreshold, 3)}`,
  ]
  return (
    <ul aria-label={`${name} probe`} className="flex flex-wrap gap-1">
      <Chip title={handler}>{handler}</Chip>
      {chips.map((c) => (
        <Chip key={c} className="bg-transparent">
          {c}
        </Chip>
      ))}
    </ul>
  )
}
