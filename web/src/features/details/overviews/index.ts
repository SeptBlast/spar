import type { ComponentType } from 'react'
import type { ObjectRef } from '@/transport/types'

/** Props every Overview renderer receives. */
export interface OverviewProps {
  objRef: ObjectRef
  /** The live object map (Secret values removed), null while loading. */
  object: Record<string, unknown> | null
  /** Select another object (an owner, a referenced object) in the same pane. */
  onSelect(ref: ObjectRef): void
}

/**
 * Kind-specific Overview renderers, keyed by "<group>/<resource>" (core
 * group empty, e.g. "/pods"). A later task registers e.g.
 * `overviews/PodOverview.tsx` here; kinds without an entry use the generic
 * Overview (metadata, labels, annotations, owners, conditions).
 */
const RENDERERS: Record<string, ComponentType<OverviewProps>> = {}

/** overviewFor returns the kind-specific renderer for ref, if any. */
export function overviewFor(ref: ObjectRef): ComponentType<OverviewProps> | undefined {
  return RENDERERS[`${ref.gvr.group}/${ref.gvr.resource}`]
}
