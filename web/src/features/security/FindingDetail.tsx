import { useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { useEditorDraft } from '@/features/editor/draft'
import { confirmLeave } from '@/features/editor/leaveGuard'
import { YamlDiff } from '@/features/helm/ObjectChanges'
import { useHelmCall } from '@/features/helm/useHelmCall'
import { writeClipboard } from '@/lib/clipboard'
import type { SecurityCheck, SecurityFinding } from '@/transport/types'
import { openObject } from './openObject'

/**
 * One finding: why it matters and the suggested fix as a diff. Nothing is
 * applied from here: "Open in editor" loads the fix as unsaved edits, and
 * saving goes through the guarded Apply. The action row is where the AI layer
 * (spec §7) adds Explain and Suggest fix, from the finding and its fix.
 */
export function FindingDetail({
  paneId,
  finding,
  check,
}: {
  paneId: string
  finding: SecurityFinding
  check: SecurityCheck | undefined
}) {
  const transport = useTransport()
  const { readOnly } = useClusterGuards(finding.ref.cluster)
  const fix = useHelmCall(() => transport.call('SecurityFix', finding.ref, finding.check), [finding.id])
  const [copied, setCopied] = useState<'Copied' | 'Could not copy' | null>(null)
  const data = fix.loading ? null : fix.data

  const openInEditor = () => {
    if (!data) return
    // Only once the user has agreed to leave any unsaved edits: a suggestion
    // must not wait around for a later visit.
    confirmLeave(() => {
      useEditorDraft.getState().set({ ref: data.ref, yaml: data.after, resourceVersion: data.resourceVersion })
      openObject(paneId, data.ref)
    })
  }

  return (
    <section aria-label="Finding" className="grid max-h-[55%] shrink-0 gap-2 overflow-auto border-t p-3 text-xs">
      <h3 className="font-semibold">{finding.title}</h3>
      {check && <p>{check.why}</p>}
      {check && <p className="text-muted-foreground">Suggested fix: {check.remedy}</p>}
      {fix.loading && <p className="text-muted-foreground">Loading the fix…</p>}
      {fix.error && (
        <p role="alert" className="text-status-error">
          {fix.error}
        </p>
      )}
      {data && (
        <>
          {data.created && <p>This is a new object; Spar does not create it for you.</p>}
          <YamlDiff label="Suggested fix" original={data.before} modified={data.after} />
          <div className="flex flex-wrap items-center gap-2">
            {data.editable && (
              <GuardedButton size="xs" readOnly={readOnly} onClick={openInEditor}>
                Open in editor
              </GuardedButton>
            )}
            <Button
              size="xs"
              variant="outline"
              onClick={() =>
                writeClipboard(data.after).then(
                  () => setCopied('Copied'),
                  () => setCopied('Could not copy'),
                )
              }
            >
              {copied ?? 'Copy fixed YAML'}
            </Button>
          </div>
        </>
      )}
    </section>
  )
}
