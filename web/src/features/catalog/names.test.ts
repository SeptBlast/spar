import { describe, expect, it } from 'vitest'
import { middleTruncate, sourceLabel } from './names'

describe('middleTruncate', () => {
  it('shortens an EKS ARN by eliding the account id', () => {
    expect(middleTruncate('arn:aws:eks:ap-south-1:123456789012:cluster/prod-uat')).toBe(
      'arn:aws:eks:ap-south-1:…/cluster/prod-uat',
    )
  })

  it('leaves short names alone', () => {
    expect(middleTruncate('ss-inw02')).toBe('ss-inw02')
  })

  it('cuts other long names in the middle, keeping both ends', () => {
    const long = 'gke_my-very-long-project-name_us-central1-a_production-cluster-main'
    const out = middleTruncate(long, 32)
    expect(out.length).toBe(32)
    expect(out).toContain('…')
    expect(long.startsWith(out.slice(0, out.indexOf('…')))).toBe(true)
    expect(long.endsWith(out.slice(out.indexOf('…') + 1))).toBe(true)
  })
})

describe('sourceLabel', () => {
  it('is the basename of a file or folder source', () => {
    expect(sourceLabel('/home/u/.kube/config')).toBe('config')
    expect(sourceLabel('/home/u/.kube/configs/')).toBe('configs')
    expect(sourceLabel('C:\\Users\\u\\.kube\\config')).toBe('config')
    expect(sourceLabel('')).toBe('kubeconfig')
  })
})
