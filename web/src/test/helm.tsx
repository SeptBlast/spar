// Fixtures shared by the Helm tests.
import { Suspense } from 'react'
import userEvent from '@testing-library/user-event'
import ChartsView from '@/features/helm/ChartsView'
import HelmActionHost from '@/features/helm/HelmActionHost'
import { useHelm } from '@/features/helm/helmStore'
import ReleasesView from '@/features/helm/ReleasesView'
import { FIRST_PANE } from '@/state/panes'
import type { MemoryHandlers } from '@/transport/memory'
import type { ClusterTags, HelmChartInfo, HelmPlan, HelmRelease, HelmReleaseDetail, HelmRevision } from '@/transport/types'
import { clusterInfo, renderWithSpar } from './spar'

export const release: HelmRelease = {
  namespace: 'team-a',
  name: 'web',
  revision: 2,
  status: 'deployed',
  chart: 'site',
  chartVersion: '1.2.0',
  appVersion: '3.0',
  updated: '2026-01-02T03:04:05Z',
}

export const detail: HelmReleaseDetail = {
  ...release,
  description: 'Upgrade complete',
  notes: 'Enjoy.',
  values: 'replicas: 2\n',
  computedValues: 'replicas: 2\nimage: x\n',
  manifest: 'kind: Deployment\n',
}

export const revisions: HelmRevision[] = [
  { ...release, description: 'Upgrade complete' },
  { ...release, revision: 1, status: 'superseded', chartVersion: '1.1.0', description: 'Install complete' },
]

export const chartInfo: HelmChartInfo = {
  name: 'site',
  version: '1.3.0',
  appVersion: '3.1',
  description: 'A static site',
  readme: '# Site\nServes pages.',
  values: 'replicas: 1\n',
  versions: ['1.3.0', '1.2.0'],
}

export const plan = (risks: string[] = [], over: Partial<HelmPlan> = {}): HelmPlan => ({
  chart: 'site',
  chartVersion: '1.3.0',
  version: 'v1.3.0',
  chartDigest: 'sha256:abc',
  revision: 2,
  revisionDeployed: '2026-01-02T03:04:05Z',
  current: '',
  new: '',
  changes: [
    { id: 'apps/Deployment/team-a/web', apiVersion: 'apps/v1', kind: 'Deployment', namespace: 'team-a', name: 'web', change: 'changed', current: 'replicas: 2', new: 'replicas: 0' },
  ],
  risks,
  hooks: [{ kind: 'Job', name: 'migrate', events: ['pre-upgrade'] }],
  crds: [],
  ...over,
})

export const helmHandlers = (over: MemoryHandlers = {}): MemoryHandlers => ({
  HelmReleases: async () => [release],
  HelmRelease: async () => detail,
  HelmHistory: async () => revisions,
  HelmSearchCharts: async () => [{ repo: 'local', name: 'site', version: '1.3.0', appVersion: '3.1', description: 'A static site' }],
  HelmRepos: async () => [{ name: 'local', url: 'https://charts.example', username: '', updated: '' }],
  HelmChartInfo: async () => chartInfo,
  HelmUpgradePreview: async () => plan(),
  HelmInstallPreview: async () => plan([], { revision: 0, revisionDeployed: '' }),
  HelmUpgrade: async () => 'session-1',
  HelmInstall: async () => 'session-3',
  HelmRollback: async () => 'session-2',
  HelmUninstall: async () => 'session-4',
  ...over,
})

const DEFAULT_TAGS: ClusterTags = { production: false, readOnly: false }

/** Renders the releases view or the charts view with the Helm dialogs. */
export async function renderHelm(view: 'releases' | 'charts', over: MemoryHandlers = {}, tags: ClusterTags = DEFAULT_TAGS) {
  const user = userEvent.setup()
  const r = await renderWithSpar(
    <Suspense>
      {view === 'releases' ? <ReleasesView paneId={FIRST_PANE} /> : <ChartsView paneId={FIRST_PANE} />}
      <HelmActionHost />
    </Suspense>,
    { ListClusters: async () => [clusterInfo('c1', { tags })], ...helmHandlers(over) },
  )
  return { ...r, user }
}

/** The calls of one method, as [method, ...args]. */
export const calls = (t: { calls: unknown[][] }, method: string) => t.calls.filter((c) => c[0] === method)

export const resetHelm = () => useHelm.setState({ selected: {}, request: null, version: 0 })
