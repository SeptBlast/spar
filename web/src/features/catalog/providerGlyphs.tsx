import type { ClusterProvider } from '@/transport/types'
import { cn } from '@/lib/utils'
import { PROVIDER_LABEL } from './names'

/**
 * Provider glyphs (spec §6.3). These are Spar's own monogram badges, drawn
 * in-house: a three-letter monogram in a provider-specific outline. They
 * are not vendor logos (ADR 0001/0007). Generic clusters (RKE2, k3s,
 * kubeadm) get a small plain hexagon.
 */

/** Outline per provider, in a 24x12 box: notched, pill, slanted. */
const OUTLINE: Record<Exclude<ClusterProvider, 'generic'>, string> = {
  eks: 'M3 0.5 H21 L23.5 3 V9 L21 11.5 H3 L0.5 9 V3 Z',
  gke: 'M6 0.5 H18 A5.5 5.5 0 0 1 18 11.5 H6 A5.5 5.5 0 0 1 6 0.5 Z',
  aks: 'M4 0.5 H23.5 L20 11.5 H0.5 Z',
}

interface ProviderGlyphProps {
  provider: ClusterProvider
  className?: string
  'data-testid'?: string
}

export function ProviderGlyph({ provider, className, ...rest }: ProviderGlyphProps) {
  const label = PROVIDER_LABEL[provider]
  if (provider === 'generic') {
    return (
      <svg
        role="img"
        aria-label={label}
        viewBox="0 0 24 12"
        className={cn('h-3 w-6 shrink-0', className)}
        data-provider={provider}
        {...rest}
      >
        <path d="M12 1 L16.5 3.5 V8.5 L12 11 L7.5 8.5 V3.5 Z" fill="none" stroke="currentColor" strokeWidth="1" />
      </svg>
    )
  }
  return (
    <svg
      role="img"
      aria-label={label}
      viewBox="0 0 24 12"
      className={cn('h-3 w-6 shrink-0', className)}
      data-provider={provider}
      {...rest}
    >
      <path d={OUTLINE[provider]} fill="none" stroke="currentColor" strokeWidth="1" />
      <text
        x="12"
        y="8.6"
        textAnchor="middle"
        fontSize="7"
        fontWeight="700"
        fill="currentColor"
        fontFamily="ui-sans-serif, system-ui, sans-serif"
        letterSpacing="0.2"
      >
        {label}
      </text>
    </svg>
  )
}
