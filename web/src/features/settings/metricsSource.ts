import type { MetricsSource } from '@/transport/types'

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
