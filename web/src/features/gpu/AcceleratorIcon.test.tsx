import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { Accelerator } from '@/transport/types'
import { AcceleratorIcon } from './AcceleratorIcon'

const accel = (over: Partial<Accelerator>): Accelerator => ({
  vendor: 'nvidia',
  family: 'Hopper',
  product: 'NVIDIA-H100-80GB-HBM3',
  memoryMiB: 81559,
  mig: false,
  resource: 'nvidia.com/gpu',
  count: 8,
  allocatable: 8,
  ...over,
})

describe('AcceleratorIcon', () => {
  it('AcceleratorIcon renders family badge and aria-label', () => {
    const cases: [Accelerator, string, string][] = [
      [accel({}), 'Hopper', 'H100 80GB (Hopper) accelerator'],
      [accel({ family: 'Ada Lovelace', product: 'NVIDIA-L40S' }), 'Ada', 'L40S (Ada Lovelace) accelerator'],
      [accel({ family: 'Blackwell', product: 'NVIDIA-B200' }), 'Blackwell', 'B200 (Blackwell) accelerator'],
      [accel({ family: 'Unknown (nvidia)', product: '' }), '?', 'NVIDIA (Unknown) accelerator'],
    ]
    for (const [a, badge, label] of cases) {
      const { unmount } = render(<AcceleratorIcon accelerator={a} />)
      const img = screen.getByRole('img', { name: label })
      expect(img.querySelector('svg')).not.toBeNull()
      expect(screen.getByTestId('accelerator-badge')).toHaveTextContent(badge)
      expect(screen.queryByTestId('mig-mark')).toBeNull()
      unmount()
    }
  })

  it('maps every family and non-GPU vendor to its badge', () => {
    const cases: [Partial<Accelerator>, string][] = [
      [{ family: 'Ampere' }, 'Ampere'],
      [{ family: 'Turing' }, 'Turing'],
      [{ family: 'Volta' }, 'Volta'],
      [{ vendor: 'amd', family: 'CDNA', product: 'AMD-Instinct-MI300X' }, 'CDNA'],
      [{ vendor: 'google', family: 'Unknown (google)', product: '' }, 'TPU'],
      [{ vendor: 'aws', family: 'Unknown (aws)', product: '' }, 'Neuron'],
      [{ vendor: 'habana', family: 'Unknown (habana)', product: '' }, 'Gaudi'],
      [{ vendor: 'amd', family: 'Unknown (amd)', product: '' }, '?'],
    ]
    for (const [over, badge] of cases) {
      const { unmount } = render(<AcceleratorIcon accelerator={accel(over)} />)
      expect(screen.getByTestId('accelerator-badge')).toHaveTextContent(badge)
      unmount()
    }
  })

  it('tints by vendor through a theme token and marks MIG nodes', () => {
    render(<AcceleratorIcon accelerator={accel({ mig: true, resource: 'nvidia.com/mig-1g.10gb' })} size={20} />)
    const root = screen.getByTestId('accelerator-icon')
    expect(root).toHaveAttribute('data-vendor', 'nvidia')
    expect(root.style.color).toBe('var(--accel-nvidia)')
    expect(screen.getByTestId('mig-mark')).toHaveTextContent('MIG')
    expect(screen.getByTestId('mig-mark')).toHaveAttribute('aria-hidden', 'true')
    expect(root).toHaveAccessibleName('H100 80GB (Hopper) MIG accelerator')
    expect(root.querySelector('svg')).toHaveAttribute('width', '20')
  })

  it('unknown vendors use the neutral tint and the badge can be hidden', () => {
    render(<AcceleratorIcon accelerator={accel({ vendor: 'acme', family: 'Unknown (acme)', product: '' })} badge={false} />)
    expect(screen.getByTestId('accelerator-icon').style.color).toBe('var(--accel-unknown)')
    expect(screen.queryByTestId('accelerator-badge')).toBeNull()
  })
})
