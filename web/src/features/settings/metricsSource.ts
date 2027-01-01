import type { ClusterInfo, MetricsSecretTarget, MetricsSource } from '@/transport/types'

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

/** originOf is the URL's scheme and host, or '' when it is not a URL. */
export const originOf = (url: string | undefined) => {
  try {
    return new URL(url ?? '').origin
  } catch {
    return ''
  }
}

// A URL still being typed has no host yet. Not new URL: it rejects some URLs
// Go accepts (https://host.1), and those are complete.
const hasHost = (url: string) => /^https?:\/\/(\[[^\]]+\]|[^[/?#:]+)/i.test(url)

/**
 * A typed password or token, with what it was typed for: the context (file and
 * name) that held the cluster ID then, and the URL, sent as origin: the backend
 * takes the origin, as it does of the saved URL.
 */
export interface TypedSecret extends MetricsSecretTarget {
  value: string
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
  // Until the typed URL has a host, later keystrokes bind to the newer one.
  origin: prev?.value && hasHost(prev.origin) ? prev.origin : (src?.url ?? ''),
})

/** Why a typed secret was not stored. */
export const DROP_REASONS = {
  contexts: 'Contexts changed: enter the password or token again.',
  url: 'The URL changed: enter the password or token again.',
}

/** A secret that was not stored, until it is typed again or dismissed. */
export interface DroppedSecret {
  file: string
  context: string
  reason: keyof typeof DROP_REASONS
}

export const sameContext = (a: { file: string; context: string }, b: { file: string; context: string }) =>
  a.file === b.file && a.context === b.context

/** addDropped lists each context once, with its latest reason. */
export const addDropped = (list: DroppedSecret[], more: DroppedSecret[]) => [
  ...list.filter((d) => !more.some((m) => sameContext(d, m))),
  ...more,
]
