import type { ComponentType } from 'react'
import type { ObjectRef } from '@/transport/types'
import { PodOverview } from './PodOverview'

/** Props every Overview renderer receives. */
export interface OverviewProps {
  /** The pane showing the object: links navigate it, with history. */
  paneId: string
  objRef: ObjectRef
  /** The live object map (Secret values removed), null while loading. */
  object: Record<string, unknown> | null
  /** Select another object (an owner, a referenced object) in the same pane. */
  onSelect(ref: ObjectRef): void
}

/**
 * Kind-specific Overview renderers (spec §6.6), keyed by
 * "<group>/<resource>" (core group empty, e.g. "/pods"). Kinds without an
 * entry use the generic Overview (metadata, labels, annotations, owners,
 * conditions). Deployment, Node and Service follow the Pod pattern.
 */
const RENDERERS: Record<string, ComponentType<OverviewProps>> = {
  '/pods': PodOverview,
}

/** overviewFor returns the kind-specific renderer for ref, if any. */
export function overviewFor(ref: ObjectRef): ComponentType<OverviewProps> | undefined {
  return RENDERERS[`${ref.gvr.group}/${ref.gvr.resource}`]
}
