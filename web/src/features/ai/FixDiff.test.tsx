import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { parse, stringify } from 'yaml'
import { READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import { SparError } from '@/transport/transport'
import type { AIAnswer, KubeObject, ObjectRef } from '@/transport/types'
import { AnswerCard } from './AnswerCard'
import { FixDiff } from './FixDiff'
import { changedLines, keepServerFields, kubectlApply } from './fixText'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const REF: ObjectRef = { cluster: 'c1', gvr: { group: 'apps', version: 'v1', resource: 'deployments' }, namespace: 'default', name: 'web' }
const live = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: default
  resourceVersion: "5"
  uid: u
spec:
  paused: true
  replicas: 2
status:
  replicas: 2
`
const patch = `kind: Deployment
apiVersion: apps/v1
metadata: {name: web, namespace: default}
spec:
  replicas: 3
  paused: true
`
const obj = (yaml: string, rv: string): KubeObject => ({ ref: REF, yaml, resourceVersion: rv, kind: 'Deployment' })
const lines = () => screen.getAllByTestId('diff-line').map((l) => l.textContent)
const applies = (calls: unknown[][]) => calls.filter((c) => c[0] === 'Apply')

async function show(over: MemoryHandlers = {}) {
  return renderWithSpar(<FixDiff objRef={REF} patch={patch} resourceVersion="5" />, {
    Get: async () => obj(live, '5'),
    Apply: async () => obj(patch, '6'),
    ...over,
  })
}

describe('changedLines', () => {
  it('keeps only what differs, with where each run starts', () => {
    expect(changedLines('a\nb\nc\nd\ne\n', 'a\nB\nc\nd\ne\nf\n')).toEqual([
      { at: 2, removed: ['b'], added: ['B'] },
      { at: 6, removed: [], added: ['f'] },
    ])
    expect(changedLines('a\nb\n', 'b\n')).toEqual([{ at: 1, removed: ['a'], added: [] }])
    expect(changedLines('a\n', 'a\n')).toEqual([])
  })
  it('shows one run when the texts are too long to match line by line', () => {
    const many = (p: string) => Array.from({ length: 3000 }, (_, i) => `${p}${i}`).join('\n')
    const [run, ...rest] = changedLines(many('a'), many('b'))
    expect(rest).toEqual([])
    expect(run.removed).toHaveLength(3000)
  })
})

describe('kubectlApply', () => {
  it.each(['a: 1\n', 'a: |\n EOF\nSPAR_EOF\nrm -rf ~', 'a: "x\rEOF\recho PWNED\r"', 'a: "SPAR_EOF\rSPAR_EOF_1\r"'])(
    'ends the here-document only at its end: %j',
    (text) => {
      const command = kubectlApply(text)
      const end = /^kubectl apply -f - <<'(SPAR_EOF\w*)'\n/.exec(command)![1]
      // No line of the patch, whatever ends it, is the delimiter.
      expect(text).not.toContain(end)
      expect(command.split(/\r\n|\r|\n/).filter((l) => l === end)).toHaveLength(1)
      expect(command.endsWith(`\n${end}`)).toBe(true)
    },
  )
})

describe('keepServerFields', () => {
  const latest = 'metadata:\n  annotations:\n    kubectl.kubernetes.io/last-applied-configuration: new\nstatus:\n  phase: "yes"\n'
  it('takes status and last-applied from the latest object', () => {
    const mine = 'metadata:\n  annotations:\n    kubectl.kubernetes.io/last-applied-configuration: old\nspec:\n  mode: "0644"\nstatus:\n  phase: old\n'
    const out = keepServerFields(mine, latest)
    // Quoted as YAML 1.1 needs, which is what Apply reads.
    expect(out).toContain('"mode": "0644"')
    expect(out).toContain('"phase": "yes"')
    expect(out).toContain('"kubectl.kubernetes.io/last-applied-configuration": "new"')
    expect(out).not.toContain('old')
  })
  it('quotes every string, so that none is another type to Apply', () => {
    const data = { a: '0o17', '0o1': 'b', c: '-_0', d: 'x\ny\n', e: '\tz', f: 'a long line of words that goes on\n\nand on, past any folding width there is', g: 'p\u2028q\u0085r' }
    const out = keepServerFields(stringify({ data }), 'status: {ok: "true"}\n')
    for (const s of ['"0o17"', '"0o1": "b"', '"-_0"']) expect(out).toContain(s)
    // Go reads these as line breaks: they are escaped.
    expect(out).not.toMatch(/[\u0085\u2028\u2029]/)
    expect(parse(out, { version: '1.1' })).toEqual({ data, status: { ok: 'true' } })
  })

  it('leaves a patch that already agrees as it is', () => {
    expect(keepServerFields(latest, latest)).toBe(latest)
    expect(keepServerFields('spec: {}\n', 'spec: {a: 1}\n')).toBe('spec: {}\n')
    expect(keepServerFields('status: {}\n', 'spec: {}\n')).not.toContain('status')
  })
})

describe('FixDiff', () => {
  it('shows only changed lines and applies with the version it compared against', async () => {
    const { t } = await show()
    await waitFor(() => expect(lines()).toEqual(['-   replicas: 2', '+   replicas: 3']))
    expect(applies(t.calls)).toHaveLength(0)
    await userEvent.click(screen.getByRole('button', { name: 'Apply' }))
    expect(await screen.findByText('Applied.')).toBeInTheDocument()
    expect(applies(t.calls)).toEqual([['Apply', REF, patch, '5']])
    expect(screen.queryByRole('button', { name: 'Apply' })).not.toBeInTheDocument()
  })

  it('applies against the version the fix was made from, not the one on screen', async () => {
    const { t } = await show({ Get: async () => obj(live, '7') })
    await userEvent.click(await screen.findByRole('button', { name: 'Apply' }))
    await screen.findByText('Applied.')
    expect(applies(t.calls)).toEqual([['Apply', REF, patch, '5']])
  })

  it('lists a field the backend found behind a line break JavaScript does not see', async () => {
    // What core gives for `replicas: 2 # ok\u2028  paused: false`.
    await renderWithSpar(
      <FixDiff objRef={REF} patch={'apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: default\nspec:\n  hidden: true\n  paused: true\n  replicas: 2\n'} resourceVersion="5" />,
      { Get: async () => obj(live, '5') },
    )
    await waitFor(() => expect(lines()).toEqual(['+   hidden: true']))
  })

  it('re-applies over a conflict without putting an old status back', async () => {
    let now = obj(live, '5')
    const mine = patch + 'status:\n  replicas: 2\n'
    const { t } = await renderWithSpar(<FixDiff objRef={REF} patch={mine} resourceVersion="5" />, {
      Get: async () => now,
      Apply: async (_r, _y, rv) => {
        if (rv === '5') {
          now = obj(live.replace('status:\n  replicas: 2', 'status:\n  replicas: 7'), '9')
          throw new SparError('conflict', 'modified')
        }
        return now
      },
    })
    await userEvent.click(await screen.findByRole('button', { name: 'Apply' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Re-apply mine on latest' }))
    await screen.findByText('Applied.')
    const [, , sent, rv] = applies(t.calls)[1]
    expect(rv).toBe('9')
    expect(sent).toContain('"replicas": 7')
  })

  it('copies the kubectl equivalent', async () => {
    const user = userEvent.setup()
    await show()
    await user.click(screen.getByRole('button', { name: 'Copy' }))
    expect(await navigator.clipboard.readText()).toBe(kubectlApply(patch))
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument()
  })

  it('shows a change in an integer too large for a number', async () => {
    const big = (n: string) => `apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  id: ${n}\n`
    await renderWithSpar(<FixDiff objRef={REF} patch={big('9007199254740992')} resourceVersion="5" />, {
      Get: async () => obj(big('9007199254740993'), '5'),
    })
    await waitFor(() => expect(lines()).toEqual(['-   id: 9007199254740993', '+   id: 9007199254740992']))
  })

  it('opens the conflict view when the object moved on', async () => {
    let rv = '5'
    await show({
      Get: async () => obj(live, rv),
      Apply: async () => {
        rv = '9'
        throw new SparError('conflict', 'the object has been modified')
      },
    })
    await userEvent.click(await screen.findByRole('button', { name: 'Apply' }))
    expect(await screen.findByRole('dialog', { name: 'web changed on the server' })).toBeInTheDocument()
  })

  it('shows a refusal, and nothing for a cancelled confirmation', async () => {
    let message = 'cancelled by user'
    await show({
      Apply: async () => {
        throw new SparError('forbidden', message)
      },
    })
    const apply = await screen.findByRole('button', { name: 'Apply' })
    await userEvent.click(apply)
    await waitFor(() => expect(apply).toBeEnabled())
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    message = 'cluster is read-only'
    await userEvent.click(apply)
    expect(await screen.findByRole('alert')).toHaveTextContent('cluster is read-only')
  })

  it('offers no Apply on a read-only cluster', async () => {
    await show({ ListClusters: async () => [clusterInfo('c1', { tags: { readOnly: true, production: false } })] })
    const apply = await screen.findByRole('button', { name: 'Apply' })
    expect(apply).toBeDisabled()
    expect(apply.parentElement).toHaveAttribute('title', READ_ONLY_TOOLTIP)
  })

  it('says when there is nothing to change, or the object cannot be read', async () => {
    const first = await show({ Get: async () => obj(patch, '5') })
    expect(await screen.findByText('The object already matches this patch.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Apply' })).not.toBeInTheDocument()
    first.unmount()
    await show({
      Get: async () => {
        throw new SparError('not_found', 'gone')
      },
    })
    expect(await screen.findByRole('alert')).toHaveTextContent('gone')
  })
})

describe('AnswerCard patch', () => {
  it('says why a fix cannot be applied', async () => {
    await renderWithSpar(
      <AnswerCard answer={{ ...answer, patchBlocked: 'Spar hid values in this object' }} objRef={REF} onSelect={() => {}} />,
    )
    expect(screen.getByText('Spar hid values in this object')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Apply/ })).not.toBeInTheDocument()
  })

  const answer: AIAnswer = { likelyCause: 'c', evidence: [], nextSteps: [], patch }
  it('is text only unless it is for this object', async () => {
    const { t } = await renderWithSpar(<AnswerCard answer={answer} objRef={REF} onSelect={() => {}} />)
    expect(screen.getByRole('region', { name: 'Diagnosis' })).toHaveTextContent('replicas: 3')
    expect(screen.queryByRole('button', { name: /Apply|Copy/ })).not.toBeInTheDocument()
    expect(t.calls.some((c) => c[0] === 'Get')).toBe(false)
  })
  it('is a diff with Apply when it is', async () => {
    await renderWithSpar(<AnswerCard answer={{ ...answer, patchApplies: true, resourceVersion: '5' }} objRef={REF} onSelect={() => {}} />, { Get: async () => obj(live, '5') })
    expect(await screen.findByRole('button', { name: 'Apply' })).toBeEnabled()
  })
})
