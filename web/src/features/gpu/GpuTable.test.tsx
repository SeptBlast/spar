import { render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { GPUStat } from '@/transport/types'
import { GpuTable } from './GpuTable'

export function gpu(over: Partial<GPUStat> = {}): GPUStat {
  return {
    node: 'n1',
    index: '0',
    uuid: 'GPU-0',
    model: 'NVIDIA H100',
    util: 75,
    fbUsedMiB: 1024,
    fbFreeMiB: 3072,
    tempC: 61,
    powerW: 301.4,
    lastXid: 0,
    xids24h: 0,
    ...over,
  }
}

const rows = () => screen.getAllByRole('row').slice(1)
const cells = (row: HTMLElement) => within(row).getAllByRole('cell').map((c) => c.textContent)

describe('GpuTable', () => {
  it('lists a row per GPU and MIG instance with its values and pod', () => {
    render(
      <GpuTable
        gpus={[gpu({ namespace: 'ml', pod: 'train-0' }), gpu({ index: '1', instance: '3', uuid: 'GPU-1' })]}
      />,
    )
    expect(rows()).toHaveLength(2)
    expect(cells(rows()[0])).toEqual(['0', 'NVIDIA H100', '75%', '1Gi / 4Gi', '61 °C', '301 W', '0', '0', 'ml/train-0'])
    expect(cells(rows()[1])[0]).toBe('1/3')
  })

  it('shows what is not reported as —, not zero', () => {
    render(
      <GpuTable
        gpus={[gpu({ util: null, fbUsedMiB: null, fbFreeMiB: null, tempC: null, powerW: null, lastXid: null, xids24h: null })]}
      />,
    )
    expect(cells(rows()[0]).slice(2)).toEqual(['—', '—', '—', '—', '—', '—', '—'])
  })

  it('shows only what is used where the free memory is not known to be the row’s', () => {
    render(<GpuTable gpus={[gpu({ fbFreeMiB: null, namespace: 'ml', pod: 'a' })]} />)
    expect(cells(rows()[0])[3]).toBe('1Gi')
  })

  it('marks a GPU with a XID error red and shows the code', () => {
    render(<GpuTable gpus={[gpu({ lastXid: 79, xids24h: 2 }), gpu({ index: '1', uuid: 'GPU-1' })]} />)
    expect(rows()[0]).toHaveClass('text-status-error')
    expect(cells(rows()[0])[6]).toBe('79')
    expect(rows()[1]).not.toHaveClass('text-status-error')
  })
})
