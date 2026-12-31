import type { ClusterInfo, MetricsSource } from '@/transport/types'

const trimmed = (v: string | undefined) => v || undefined

/**
 * cleanSource keeps the fields the source's mode uses, so a mode switch leaves
 * nothing behind; undefined is plain auto-detection.
 */
export function cleanSource(src: MetricsSource | undefined): MetricsSource | undefined {
  if (!src) return undefined
  const tenant = trimmed(src.tenant)
  switch (src.mode) {
    case 'off':
      return { mode: 'off' }
    case 'service':
      return {
        mode: 'service',
        namespace: trimmed(src.namespace),
        service: trimmed(src.service),
        port: trimmed(src.port),
        scheme: trimmed(src.scheme),
        pathPrefix: trimmed(src.pathPrefix),
        tenant,
      }
    case 'url':
      return {
        mode: 'url',
        url: trimmed(src.url),
        auth: src.auth,
        username: src.auth === 'basic' ? trimmed(src.username) : undefined,
        caFile: trimmed(src.caFile),
        tenant,
      }
    case undefined:
    case 'auto':
      return tenant ? { tenant } : undefined
    default:
      // Written by hand or by a newer Spar: kept, never silently dropped.
      return src
  }
}

/** unknownMode is the source's mode when this version of Spar lacks it. */
export const unknownMode = (src: MetricsSource | undefined): string | undefined =>
  src?.mode && !['auto', 'service', 'url', 'off'].includes(src.mode) ? src.mode : undefined

/** needsSecret reports a source whose password or token is in the Keychain. */
export const needsSecret = (src: MetricsSource | undefined) =>
  src?.mode === 'url' && (src.auth === 'basic' || src.auth === 'bearer')

/**
 * A typed password or token, with what it was typed for: the context (file and
 * name) that held the cluster ID then, and the URL's origin.
 */
export interface TypedSecret {
  value: string
  file: string
  context: string
  origin: string
}

const originOf = (url: string | undefined) => {
  try {
    return new URL(url ?? '').origin
  } catch {
    return ''
  }
}

/**
 * typedSecret is the record after the field changes to value: what the first
 * keystroke was typed for stays until the field is emptied.
 */
export const typedSecret = (
  prev: TypedSecret | undefined,
  value: string,
  cluster: ClusterInfo,
  src: MetricsSource | undefined,
): TypedSecret => ({
  value,
  file: prev?.value ? prev.file : cluster.file,
  context: prev?.value ? prev.context : cluster.name,
  origin: (prev?.value && prev.origin) || originOf(src?.url),
})

/** stillFor reports whether what now holds the ID is what the secret was typed for. */
export const stillFor = (s: TypedSecret, cluster: ClusterInfo | undefined, src: MetricsSource | undefined) =>
  !!cluster &&
  cluster.file === s.file &&
  cluster.name === s.context &&
  needsSecret(src) &&
  s.origin !== '' &&
  originOf(src?.url) === s.origin
