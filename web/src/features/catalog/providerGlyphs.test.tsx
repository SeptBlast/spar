import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ProviderGlyph } from './providerGlyphs'

describe('ProviderGlyph', () => {
  it('draws a glyph for every provider, including generic', () => {
    for (const [p, label] of [['eks', 'EKS'], ['gke', 'GKE'], ['aks', 'AKS'], ['generic', 'Kubernetes']] as const) {
      render(<ProviderGlyph provider={p} data-testid={`g-${p}`} />)
      expect(screen.getByTestId(`g-${p}`)).toHaveAttribute('aria-label', label)
    }
  })
})
