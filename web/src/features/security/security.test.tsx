import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Suspense } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { Workspace } from '@/app/Workspace'
import { DetailPanel } from '@/features/details/DetailPanel'
import { sameRef, useEditorDraft } from '@/features/editor/draft'
import { confirmLeave } from '@/features/editor/leaveGuard'
import { YamlEditor } from '@/features/editor/YamlEditor'
import { FIRST_PANE, usePanes } from '@/state/panes'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import type { ClusterTags, ObjectRef, SecurityFinding, SecurityPosture, TrivyReport } from '@/transport/types'
import { groupReports } from './severity'
import PostureView, { MAX_FINDINGS } from './PostureView'
import VulnerabilitiesView, { MAX_GROUPS } from './VulnerabilitiesView'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

afterEach(() => useEditorDraft.setState({ draft: null }))

const webRef: ObjectRef = {
  cluster: 'c1',
  gvr: { group: 'apps', version: 'v1', resource: 'deployments' },
  namespace: 'shop',
  name: 'web',
}
const nsRef: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'namespaces' }, namespace: '', name: 'shop' }

const privileged: SecurityFinding = {
  id: 'privileged/Deployment/shop/web',
  check: 'privileged',
  severity: 'critical',
  kind: 'Deployment',
  ref: webRef,
  title: 'Privileged container: app',
}
const netpol: SecurityFinding = {
  id: 'no-network-policy/Namespace//shop',
  check: 'no-network-policy',
  severity: 'medium',
  kind: 'Namespace',
  ref: nsRef,
  title: 'Namespace without a NetworkPolicy',
}

const posture: SecurityPosture = {
  findings: [privileged, netpol],
  summary: { total: 2, bySeverity: { critical: 1, medium: 1 }, byCheck: { privileged: 1, 'no-network-policy': 1 } },
  checks: [
    { id: 'privileged', title: 'Privileged container', severity: 'critical', why: 'Breaking out is trivial.', remedy: 'Sets privileged to false.' },
    { id: 'no-network-policy', title: 'No NetworkPolicy', severity: 'medium', why: '', remedy: 'A default-deny policy.' },
  ],
  skipped: [],
}

const BEFORE = 'privileged: true\n'
const AFTER = 'privileged: false\n'

const handlers = (over: MemoryHandlers = {}): MemoryHandlers => ({
  SecurityPosture: async () => posture,
  SecurityFix: async (ref, check) =>
    check === 'privileged'
      ? { ref, before: BEFORE, after: AFTER, resourceVersion: '7', created: false, editable: true }
      : { ref, before: '', after: 'kind: NetworkPolicy\n', resourceVersion: '', created: true, editable: false },
  ...over,
})

async function renderPosture(over: MemoryHandlers = {}, tags: ClusterTags = { production: false, readOnly: false }) {
  const user = userEvent.setup()
  const r = await renderWithSpar(<PostureView paneId={FIRST_PANE} />, {
    ListClusters: async () => [clusterInfo('c1', { tags })],
    ...handlers(over),
  })
  await screen.findByRole('table', { name: 'Findings' })
  return { ...r, user }
}

const findingRows = () => within(screen.getByRole('table', { name: 'Findings' })).queryAllByRole('row').slice(1)

describe('posture', () => {
  it('lists findings and filters them by severity and check', async () => {
    const { user, t } = await renderPosture()
    await screen.findByRole('button', { name: privileged.title })
    expect(findingRows()).toHaveLength(2)
    expect(t.calls).toContainEqual(['SecurityPosture', 'c1', { namespace: '', severity: '', check: '' }])

    await user.selectOptions(screen.getByLabelText('Severity'), 'medium')
    expect(findingRows()).toHaveLength(1)
    expect(screen.getByRole('button', { name: netpol.title })).toBeInTheDocument()

    // The summary chips toggle the same filter.
    const summary = screen.getByRole('group', { name: 'Summary' })
    await user.click(within(summary).getByRole('button', { name: '1 medium' }))
    expect(findingRows()).toHaveLength(2)
    await user.click(within(summary).getByRole('button', { name: '1 critical' }))
    expect(findingRows()).toHaveLength(1)

    await user.selectOptions(screen.getByLabelText('Check'), 'no-network-policy')
    expect(findingRows()).toHaveLength(0)
    expect(screen.getByText('No findings.')).toBeInTheDocument()
  })

  it('asks the backend for one namespace and shows what was not checked', async () => {
    const { user, t } = await renderPosture({
      SecurityPosture: async () => ({ ...posture, skipped: ['clusterroles: no permission'] }),
    })
    expect(await screen.findByText(/Not checked: clusterroles/)).toBeInTheDocument()
    await user.type(screen.getByLabelText('Namespace to check'), 'shop{Enter}')
    await waitFor(() =>
      expect(t.calls).toContainEqual(['SecurityPosture', 'c1', { namespace: 'shop', severity: '', check: '' }]),
    )
  })

  it('shows a scan error', async () => {
    await renderPosture({
      SecurityPosture: async () => {
        throw new Error('{"code":"unreachable","message":"timed out"}')
      },
    })
    expect(await screen.findByRole('alert')).toHaveTextContent('timed out')
  })

  it('opens the object of a finding', async () => {
    const { user } = await renderPosture()
    await user.click(await screen.findByRole('button', { name: 'Open Deployment web' }))
    expect(usePanes.getState().panes[0].selection).toEqual(webRef)
  })

  it('shows the fix as a diff and opens it in the editor', async () => {
    const { user } = await renderPosture()
    await user.click(await screen.findByRole('button', { name: privileged.title }))
    expect(await screen.findByTestId('diff-original')).toHaveTextContent('privileged: true')
    expect(screen.getByTestId('diff-modified')).toHaveTextContent('privileged: false')
    expect(screen.getByText(/Sets privileged to false/)).toBeInTheDocument()
    expect(screen.getByText('Breaking out is trivial.')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Open in editor' }))
    expect(useEditorDraft.getState().draft).toEqual({ ref: webRef, yaml: AFTER, resourceVersion: '7' })
    expect(usePanes.getState().panes[0].selection).toEqual(webRef)
  })

  it('offers only a copy of a new object', async () => {
    const { user } = await renderPosture()
    await user.click(await screen.findByRole('button', { name: netpol.title }))
    expect(await screen.findByText(/This is a new object/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Open in editor' })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Copy fixed YAML' }))
    expect(await screen.findByRole('button', { name: 'Copied' })).toBeInTheDocument()
    expect(await navigator.clipboard.readText()).toBe('kind: NetworkPolicy\n')
  })

  it('disables the editor on a read-only cluster', async () => {
    const { user } = await renderPosture({}, { production: false, readOnly: true })
    await user.click(await screen.findByRole('button', { name: privileged.title }))
    expect(await screen.findByRole('button', { name: 'Open in editor' })).toBeDisabled()
  })

  it('draws at most MAX_FINDINGS rows', async () => {
    const findings = Array.from({ length: MAX_FINDINGS + 1 }, (_, i) => ({ ...privileged, id: `p${i}` }))
    await renderPosture({ SecurityPosture: async () => ({ ...posture, findings }) })
    expect(await screen.findByText(`Showing ${MAX_FINDINGS} of ${MAX_FINDINGS + 1} findings; filter to see the rest.`)).toBeInTheDocument()
    expect(document.querySelectorAll('tbody tr')).toHaveLength(MAX_FINDINGS)
  }, 30_000)

  // A suggestion the user backed out of must not turn up on a later visit.
  it('keeps no draft when the user keeps editing', async () => {
    const other: ObjectRef = { ...webRef, name: 'api' }
    const user = userEvent.setup()
    await renderWithSpar(
      <Suspense>
        <PostureView paneId={FIRST_PANE} />
        <DetailPanel paneId={FIRST_PANE} />
      </Suspense>,
      {
        ...handlers(),
        Get: async (ref) => ({ ref, yaml: `name: ${ref.name}\n`, resourceVersion: '7', kind: 'Deployment' }),
        SubscribeObject: async () => 's1',
        Events: async () => [],
      },
    )
    act(() => usePanes.getState().update(FIRST_PANE, { selection: other }))
    await user.click(screen.getByRole('tab', { name: 'YAML' }))
    await user.type(await screen.findByLabelText('YAML editor'), 'x')

    await user.click(await screen.findByRole('button', { name: privileged.title }))
    await user.click(await screen.findByRole('button', { name: 'Open in editor' }))
    await user.click(screen.getByRole('button', { name: 'Keep editing' }))
    expect(useEditorDraft.getState().draft).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Open Deployment web' }))
    await user.click(screen.getByRole('button', { name: 'Discard changes' }))
    await user.click(screen.getByRole('tab', { name: 'YAML' }))
    await waitFor(() => expect(screen.getByLabelText('YAML editor')).toHaveValue('name: web\n'))

    // Agreeing to discard loads the suggestion, on the same object too.
    await user.type(screen.getByLabelText('YAML editor'), 'y')
    await user.click(screen.getByRole('button', { name: 'Open in editor' }))
    await user.click(screen.getByRole('button', { name: 'Discard changes' }))
    await waitFor(() => expect(screen.getByLabelText('YAML editor')).toHaveValue(AFTER))
  })

  it('is reached from a pane view', async () => {
    await renderWithSpar(<Workspace />, handlers())
    act(() => usePanes.getState().update(FIRST_PANE, { cluster: 'c1', view: 'security-posture' }))
    expect(await screen.findByRole('button', { name: privileged.title })).toBeInTheDocument()
  })
})

describe('a suggested fix in the editor', () => {
  const object = { ref: webRef, yaml: BEFORE, resourceVersion: '7', kind: 'Deployment' }
  const editor = (serverRV = '7') => (
    <YamlEditor objRef={webRef} serverRV={serverRV} deleted={false} readOnly={false} />
  )
  const draft = (resourceVersion: string) => ({ ref: webRef, yaml: AFTER, resourceVersion })

  it('loads as unsaved edits and saves through Apply', async () => {
    const user = userEvent.setup()
    useEditorDraft.getState().set(draft('7'))
    const { t } = await renderWithSpar(editor(), {
      Get: async () => object,
      Apply: async () => ({ ...object, yaml: AFTER, resourceVersion: '8' }),
    })
    await waitFor(() => expect(screen.getByLabelText('YAML editor')).toHaveValue(AFTER))
    expect(useEditorDraft.getState().draft).toBeNull()
    expect(t.calls.some((c) => c[0] === 'Apply')).toBe(false)
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(t.calls).toContainEqual(['Apply', webRef, AFTER, '7'])
  })

  it('is saved against the version it was made from', async () => {
    const user = userEvent.setup()
    useEditorDraft.getState().set(draft('6'))
    const { t } = await renderWithSpar(editor(), { Get: async () => object, Apply: async () => object })
    await waitFor(() => expect(screen.getByLabelText('YAML editor')).toHaveValue(AFTER))
    expect(screen.getByText('Changed on server')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(t.calls).toContainEqual(['Apply', webRef, AFTER, '6'])
  })

  it('never replaces unsaved edits', async () => {
    const user = userEvent.setup()
    await renderWithSpar(editor(), { Get: async () => object })
    const text = await screen.findByLabelText('YAML editor')
    await user.type(text, 'x')
    act(() => useEditorDraft.getState().set(draft('7')))
    expect(await screen.findByRole('alert')).toHaveTextContent('was not loaded')
    expect(text).toHaveValue(`${BEFORE}x`)
  })

  it('opens the YAML tab of the detail panel', async () => {
    await renderWithSpar(
      <Suspense>
        <DetailPanel paneId={FIRST_PANE} />
      </Suspense>,
      { Get: async () => object, SubscribeObject: async () => 's1', Events: async () => [] },
    )
    act(() => {
      useEditorDraft.getState().set(draft('7'))
      usePanes.getState().update(FIRST_PANE, { selection: webRef })
    })
    await waitFor(() => expect(screen.getByLabelText('YAML editor')).toHaveValue(AFTER))
  })

  it('is dropped when the selection moves to another object', () => {
    act(() => usePanes.getState().update(FIRST_PANE, { selection: webRef }))
    useEditorDraft.getState().set(draft('7'))
    act(() => usePanes.getState().update(FIRST_PANE, { search: 'x' }))
    expect(useEditorDraft.getState().draft).not.toBeNull()
    act(() => usePanes.getState().update(FIRST_PANE, { selection: { ...webRef, name: 'api' } }))
    expect(useEditorDraft.getState().draft).toBeNull()
  })

  it('is dropped when the object cannot be loaded', async () => {
    useEditorDraft.getState().set(draft('7'))
    await renderWithSpar(editor(), {
      Get: async () => {
        throw new Error('{"code":"not_found","message":"gone"}')
      },
    })
    expect(await screen.findByRole('alert')).toHaveTextContent('gone')
    expect(useEditorDraft.getState().draft).toBeNull()
  })

  async function openPanelYaml() {
    const user = userEvent.setup()
    const r = await renderWithSpar(
      <Suspense>
        <DetailPanel paneId={FIRST_PANE} />
      </Suspense>,
      { Get: async () => object, SubscribeObject: async () => 's1', Events: async () => [] },
    )
    act(() => usePanes.getState().update(FIRST_PANE, { selection: webRef }))
    await user.click(screen.getByRole('tab', { name: 'YAML' }))
    const text = await screen.findByLabelText('YAML editor')
    await waitFor(() => expect(text).toHaveValue(BEFORE))
    return { ...r, user, text }
  }
  /** What "Open in editor" does: a draft, and an equal but new ref selected. */
  const openFix = () =>
    act(() => {
      useEditorDraft.getState().set(draft('7'))
      usePanes.getState().update(FIRST_PANE, { selection: { ...webRef } })
    })
  const settle = () => act(() => new Promise((r) => setTimeout(r, 20)))

  it('stays in an editor already showing the object', async () => {
    const { text, t } = await openPanelYaml()
    openFix()
    await settle()
    expect(text).toHaveValue(AFTER)
    expect(t.calls.filter((c) => c[0] === 'Get')).toHaveLength(1)
  })

  it('stays after unsaved edits are discarded for it', async () => {
    const { text, user } = await openPanelYaml()
    await user.type(text, 'x')
    act(() => confirmLeave(openFix))
    await user.click(screen.getByRole('button', { name: 'Discard changes' }))
    await settle()
    expect(text).toHaveValue(AFTER)
  })

  it('leaves unsaved edits alone when the same object is selected again', async () => {
    const { text, user } = await openPanelYaml()
    await user.type(text, 'x')
    act(() => usePanes.getState().update(FIRST_PANE, { selection: { ...webRef } }))
    await settle()
    expect(text).toHaveValue(`${BEFORE}x`)
  })

  it('can be loaded again after a failure, by Retry or a new suggestion', async () => {
    const user = userEvent.setup()
    let failures = 0
    const get = async () => {
      if (failures-- > 0) throw new Error('{"code":"unreachable","message":"timed out"}')
      return object
    }
    failures = 1
    const first = await renderWithSpar(editor(), { Get: get })
    await user.click(await screen.findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.getByLabelText('YAML editor')).toHaveValue(BEFORE))
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    first.unmount()

    failures = 1
    await renderWithSpar(editor(), { Get: get })
    await screen.findByRole('button', { name: 'Retry' })
    act(() => useEditorDraft.getState().set(draft('7')))
    await waitFor(() => expect(screen.getByLabelText('YAML editor')).toHaveValue(AFTER))
  })

  it('only matches its own object', () => {
    expect(sameRef(webRef, { ...webRef })).toBe(true)
    expect(sameRef(webRef, { ...webRef, namespace: 'other' })).toBe(false)
    expect(sameRef(webRef, nsRef)).toBe(false)
  })
})

const report = (over: Partial<TrivyReport> & { name?: string }): TrivyReport => ({
  ref: {
    cluster: 'c1',
    gvr: { group: 'aquasecurity.github.io', version: 'v1alpha1', resource: 'vulnerabilityreports' },
    namespace: 'shop',
    name: over.name ?? 'r1',
  },
  type: 'vulnerability',
  workloadKind: 'Deployment',
  workloadName: 'web',
  container: 'app',
  image: 'nginx:1',
  counts: { critical: 1, high: 2, medium: 0, low: 0, unknown: 0 },
  ...over,
})

const reports = [
  report({}),
  report({ name: 'r2', container: 'sidecar', image: 'proxy:2', counts: { critical: 0, high: 1, medium: 0, low: 0, unknown: 0 } }),
  report({ name: 'r3', workloadName: 'api' }),
  report({ name: 'r4', type: 'config-audit', image: '', counts: { critical: 0, high: 0, medium: 4, low: 0, unknown: 0 } }),
]

describe('vulnerability reports', () => {
  it('groups per workload and per image', () => {
    const vulns = reports.filter((r) => r.type === 'vulnerability')
    const workloads = groupReports(vulns, 'workload')
    expect(workloads.map((g) => [g.name, g.counts.critical, g.counts.high])).toEqual([
      ['web', 1, 3],
      ['api', 1, 2],
    ])
    // One image run by two workloads is counted once.
    const images = groupReports(vulns, 'image')
    expect(images.map((g) => [g.name, g.counts.critical, g.counts.high, g.reports.length])).toEqual([
      ['nginx:1', 1, 2, 2],
      ['proxy:2', 0, 1, 1],
    ])
    expect(groupReports(reports, 'image')).toHaveLength(2)
  })

  async function renderReports(over: MemoryHandlers = {}) {
    const user = userEvent.setup()
    const r = await renderWithSpar(<VulnerabilitiesView paneId={FIRST_PANE} />, {
      SecurityReports: async () => ({ types: ['vulnerability', 'config-audit'], reports, skipped: [] }),
      SecurityReport: async () => ({
        ...reports[0],
        truncated: 3,
        items: [
          { id: 'CVE-1', severity: 'critical', title: 'Overflow', detail: '', package: 'openssl', installed: '3.0', fixed: '3.1', target: '', link: 'https://avd.example/CVE-1' },
          { id: 'CVE-2', severity: 'low', title: '', detail: 'odd', package: '', installed: '', fixed: '', target: '/x', link: 'javascript:alert(1)' },
        ],
      }),
      ...over,
    })
    return { ...r, user }
  }

  it('drills down from a workload into a report', async () => {
    const { user, t } = await renderReports()
    await user.click(await screen.findByRole('button', { name: 'shop/Deployment/web' }))
    await user.click(screen.getByRole('button', { name: /sidecar · proxy:2/ }))
    expect(await screen.findByText('Overflow')).toBeInTheDocument()
    expect(t.calls).toContainEqual(['SecurityReport', reports[1].ref])
    expect(screen.getByText('3 more not shown.')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'CVE-1' }))
    expect(t.opened).toEqual(['https://avd.example/CVE-1'])
    expect(screen.queryByRole('button', { name: 'CVE-2' })).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Open Deployment web' }))
    expect(usePanes.getState().panes[0].selection).toEqual(webRef)
  })

  it('switches to images and to other report types', async () => {
    const { user } = await renderReports()
    await screen.findByRole('button', { name: 'shop/Deployment/web' })
    await user.selectOptions(screen.getByLabelText('Group by'), 'image')
    await user.click(screen.getByRole('button', { name: 'nginx:1' }))
    expect(screen.getByRole('button', { name: /shop\/Deployment\/api · app/ })).toBeInTheDocument()

    await user.selectOptions(screen.getByLabelText('Report type'), 'config-audit')
    expect(screen.queryByLabelText('Group by')).toBeNull()
    expect(screen.getByText('4 medium')).toBeInTheDocument()
  })

  it('asks for one namespace and says what it could not read', async () => {
    const { user, t } = await renderReports({
      SecurityReports: async () => ({ types: ['vulnerability'], reports: [], skipped: ['vulnerabilityreports: forbidden'] }),
    })
    expect(await screen.findByText('No reports.')).toBeInTheDocument()
    expect(screen.getByText(/Not fully read: vulnerabilityreports/)).toBeInTheDocument()
    await user.type(screen.getByLabelText('Report namespace'), 'shop{Enter}')
    await waitFor(() => expect(t.calls).toContainEqual(['SecurityReports', 'c1', 'shop']))
  })

  it('draws at most MAX_GROUPS groups', async () => {
    const many = Array.from({ length: MAX_GROUPS + 1 }, (_, i) => report({ name: `r${i}`, workloadName: `w${i}` }))
    await renderReports({ SecurityReports: async () => ({ types: ['vulnerability'], reports: many, skipped: [] }) })
    expect(await screen.findByText(new RegExp(`Showing the worst ${MAX_GROUPS} of ${MAX_GROUPS + 1}`))).toBeInTheDocument()
    expect(screen.getByRole('list', { name: 'Scanned' }).children).toHaveLength(MAX_GROUPS)
  }, 30_000)

  it('says when the operator is absent', async () => {
    await renderReports({ SecurityReports: async () => ({ types: [], reports: [], skipped: [] }) })
    expect(await screen.findByText(/serves no Trivy Operator reports/)).toBeInTheDocument()
  })
})
