import type { ComponentType } from 'react'
import type { ObjectRef } from '@/transport/types'
import { ArgoApplicationOverview, ArgoApplicationSetOverview, FluxOverview } from '@/features/gitops/GitOpsOverview'
import { FLUX_RESOURCES } from '@/features/gitops/kinds'
import { PodOverview } from './PodOverview'
import {
  ConfigMapOverview,
  IngressOverview,
  NamespaceOverview,
  NetworkPolicyOverview,
  NodeOverview,
  PVCOverview,
  PVOverview,
  SecretOverview,
  ServiceOverview,
} from './ResourceOverviews'
import { CronJobOverview, JobOverview, WorkloadOverview } from './WorkloadOverviews'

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
 * conditions, plus spec and status as a readable tree).
 */
const RENDERERS: Record<string, ComponentType<OverviewProps>> = {
  '/pods': PodOverview,
  'apps/deployments': WorkloadOverview,
  'apps/statefulsets': WorkloadOverview,
  'apps/daemonsets': WorkloadOverview,
  'apps/replicasets': WorkloadOverview,
  'batch/jobs': JobOverview,
  'batch/cronjobs': CronJobOverview,
  '/services': ServiceOverview,
  'networking.k8s.io/ingresses': IngressOverview,
  'networking.k8s.io/networkpolicies': NetworkPolicyOverview,
  '/configmaps': ConfigMapOverview,
  '/secrets': SecretOverview,
  '/persistentvolumeclaims': PVCOverview,
  '/persistentvolumes': PVOverview,
  '/nodes': NodeOverview,
  '/namespaces': NamespaceOverview,
  'argoproj.io/applications': ArgoApplicationOverview,
  'argoproj.io/applicationsets': ArgoApplicationSetOverview,
  ...Object.fromEntries(FLUX_RESOURCES.map((r) => [`${r.group}/${r.resource}`, FluxOverview])),
}

/** overviewFor returns the kind-specific renderer for ref, if any. */
export function overviewFor(ref: ObjectRef): ComponentType<OverviewProps> | undefined {
  return RENDERERS[`${ref.gvr.group}/${ref.gvr.resource}`]
}
