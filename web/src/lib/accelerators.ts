/**
 * Accelerator extended-resource names (spec §4.9), mirroring the backend's
 * resources.AcceleratorResources table plus every nvidia.com/mig-<profile>.
 * internal/resources/accelerator_web_test.go keeps this list in sync.
 */
export const ACCELERATOR_RESOURCES: readonly string[] = [
  'nvidia.com/gpu',
  'amd.com/gpu',
  'gpu.intel.com/i915',
  'gpu.intel.com/xe',
  'habana.ai/gaudi',
  'google.com/tpu',
  'aws.amazon.com/neuron',
  'aws.amazon.com/neuroncore',
]

const MIG_PREFIX = 'nvidia.com/mig-'

/** isAccelerator reports whether a resource name is an accelerator. */
export function isAccelerator(name: string): boolean {
  return ACCELERATOR_RESOURCES.includes(name) || (name.startsWith(MIG_PREFIX) && name.length > MIG_PREFIX.length)
}
