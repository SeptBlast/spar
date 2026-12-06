import { describe, expect, it } from 'vitest'
import { friendlyName, middleTruncate, sourceLabel } from './names'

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

describe('friendlyName', () => {
  const base = { server: '', provider: 'generic' as const }
  it('turns an EKS ARN into the cluster name with region and account', () => {
    expect(friendlyName({ ...base, provider: 'eks', name: 'arn:aws:eks:ap-south-1:123456789012:cluster/prod-uat' })).toEqual({
      title: 'prod-uat',
      subtitle: 'ap-south-1 · 123456789012',
    })
  })

  it('splits a GKE context into name, location and project', () => {
    expect(friendlyName({ ...base, provider: 'gke', name: 'gke_acme-prod_us-central1-a_web' })).toEqual({
      title: 'web',
      subtitle: 'us-central1-a · acme-prod',
    })
  })

  it('reads an AKS region from the API server host', () => {
    expect(
      friendlyName({ ...base, provider: 'aks', name: 'aks-west', server: 'https://aks-west-dns-1a2b.hcp.westeurope.azmk8s.io:443' }),
    ).toEqual({ title: 'aks-west', subtitle: 'westeurope' })
  })

  it('shows the server host for other clusters', () => {
    expect(friendlyName({ ...base, name: 'kind-dev', server: 'https://127.0.0.1:6443' })).toEqual({
      title: 'kind-dev',
      subtitle: '127.0.0.1:6443',
    })
    expect(friendlyName({ ...base, name: 'odd', server: '' })).toEqual({ title: 'odd', subtitle: '' })
  })
})
