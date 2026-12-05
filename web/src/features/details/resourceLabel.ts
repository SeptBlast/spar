const BASE_LABEL: Record<string, string> = {
  cpu: 'CPU',
  memory: 'Memory',
  'ephemeral-storage': 'Ephemeral storage',
  pods: 'Pods',
}
export const BASE_ORDER = Object.keys(BASE_LABEL)

export const MIG_PREFIX = 'nvidia.com/mig-'

/** Device names of accelerator resources that are not GPUs. */
const DEVICE: Record<string, string> = {
  'google.com/tpu': 'TPU',
  'aws.amazon.com/neuron': 'Neuron',
  'aws.amazon.com/neuroncore': 'NeuronCore',
  'habana.ai/gaudi': 'Gaudi',
}

/** resourceLabel is the row label: CPU…, `GPU (nvidia.com/gpu)`, `MIG 1g.10gb (nvidia.com/mig-1g.10gb)`. */
export function resourceLabel(name: string): string {
  if (BASE_LABEL[name]) return BASE_LABEL[name]
  if (name.startsWith(MIG_PREFIX)) return `MIG ${name.slice(MIG_PREFIX.length)} (${name})`
  return `${DEVICE[name] ?? 'GPU'} (${name})`
}

