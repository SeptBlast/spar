import { X } from 'lucide-react'
import { createElement, lazy, Suspense, useEffect, useState, type ReactNode } from 'react'
import { useDockStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { AIThread } from '@/features/ai/AIThread'
import { useAIThread } from '@/features/ai/useAIThread'
import { ConfirmDeleteDialog } from '@/features/actions/ConfirmDeleteDialog'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { podTarget } from '@/features/dock/podTarget'
import { sameRef, useEditorDraft } from '@/features/editor/draft'
import { confirmLeave } from '@/features/editor/leaveGuard'
import { AcceleratorIcon } from '@/features/gpu/AcceleratorIcon'
import { useIntents } from '@/state/intents'
import { usePane, usePanes } from '@/state/panes'
import type { ObjectRef } from '@/transport/types'
import { EventsTab } from './EventsTab'
import { NodeResourcesSection } from './NodeResourcesSection'
import { Overview } from './Overview'
import { DetailActions } from './overviews/DetailActions'
import { overviewFor } from './overviews/registry'
import { isNodesRef, useNodeResources } from './useNodeResources'
import { resourceVersionOf, useObjectSubscription } from './useObjectSubscription'

// Monaco is large: load the editor chunk on first use, off the startup path.
const YamlEditor = lazy(() => import('@/features/editor/YamlEditor').then((m) => ({ default: m.YamlEditor })))

/**
 * DetailPanel shows the selected object of a pane (spec §6.4, §6.6): the
 * header action bar, then Overview (a kind-specific renderer from the
 * registry, else the generic one), YAML and Events tabs over a live
 * SubscribeObject subscription. It is
 * remounted per selection (key), so editor state and revealed Secret values
 * never outlive the selection.
 */
export function DetailPanel({ paneId }: { paneId: string }) {
  const selection = usePane(paneId)?.selection ?? null
  if (!selection) {
    return (
      <>
        <PanelHeader title="Details" />
        <p className="p-3 text-xs text-muted-foreground">Select an object to see its overview, YAML and events.</p>
      </>
    )
  }
  // Keyed by pane too: two panes on one object must not share a running AI
  // request or its preview.
  return <ObjectDetails key={JSON.stringify([paneId, selection])} paneId={paneId} objRef={selection} />
}

function ObjectDetails({ paneId, objRef: given }: { paneId: string; objRef: ObjectRef }) {
  // An equal selection from elsewhere is a new object but the same panel (the
  // key is its JSON): keeping the first one stops the editor loading again
  // over its text.
  const [objRef] = useState(given)
  const update = usePanes((s) => s.update)
  const dock = useDockStore()
  const { readOnly, production } = useClusterGuards(objRef.cluster)
  const { object, deleted, error } = useObjectSubscription(objRef)
  const [tab, setTabState] = useState('overview')
  // The YAML tab (Get + Monaco) mounts on its first visit, then stays
  // mounted so unsaved edits survive switching tabs.
  const [yamlOpened, setYamlOpened] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const setTab = (t: string) => {
    if (t === 'yaml') setYamlOpened(true)
    // Leaving a dirty editor (YAML, or a key in the overview) asks first.
    if (t !== tab) confirmLeave(() => setTabState(t))
  }
  const select = (ref: ObjectRef | null) => update(paneId, { selection: ref })
  const pod = objRef.gvr.group === '' && objRef.gvr.resource === 'pods'
  const openLogs = () => void dock.getState().openLogs(podTarget(objRef, object))
  const openShell = () => void dock.getState().openExec(podTarget(objRef, object))
  // Held here, not in the tab: switching tabs must not cancel a running reply.
  const ai = useAIThread(objRef, paneId)
  // Nothing is sent while the user keeps unsaved edits.
  const diagnose = () =>
    confirmLeave(() => {
      setTabState('ai')
      void ai.diagnose()
    })

  // Explain answers beside the editor, so unsaved edits stay where they are.
  const [explaining, setExplaining] = useState(false)
  const explain = (path: string) => {
    setExplaining(true)
    void ai.explain(path)
  }

  // Keymap and palette actions (state/intents). Guards match the buttons:
  // no shell or delete on a read-only cluster or a deleted object.
  const intent = useIntents((s) => (s.intent?.paneId === paneId ? s.intent : null))
  useEffect(() => {
    if (!intent) return
    useIntents.getState().clear()
    if (intent.action === 'edit') setTab('yaml')
    else if (intent.action === 'logs' && pod) openLogs()
    else if (intent.action === 'diagnose' && !deleted) diagnose()
    else if (intent.action === 'shell' && pod && !readOnly && !deleted) openShell()
    else if (intent.action === 'delete' && !readOnly && !deleted) setDeleting(true)
    // Handlers read the latest render; only a new intent re-runs this.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [intent])
  // A suggested fix waiting for this object opens the editor.
  const hasDraft = useEditorDraft((s) => !!s.draft && sameRef(s.draft.ref, objRef))
  useEffect(() => {
    if (hasDraft) setTab('yaml')
    // Only a new draft switches tabs.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hasDraft])
  const kindOverview = overviewFor(objRef)
  const node = isNodesRef(objRef)
  const nodeResources = useNodeResources(objRef, node)
  const accelerator = nodeResources.data?.accelerator
  const kind = typeof object?.kind === 'string' ? object.kind : objRef.gvr.resource

  return (
    <>
      <PanelHeader
        title={objRef.name}
        subtitle={objRef.namespace ? `${kind} · ${objRef.namespace}` : kind}
        icon={accelerator ? <AcceleratorIcon accelerator={accelerator} size={14} /> : undefined}
      >
        <Button variant="outline" size="xs" disabled={deleted} onClick={diagnose}>
          Diagnose
        </Button>
        <Button variant="ghost" size="icon-xs" aria-label="Close details" onClick={() => select(null)}>
          <X />
        </Button>
      </PanelHeader>
      <DetailActions
        objRef={objRef}
        readOnly={readOnly}
        deleted={deleted}
        onEdit={() => setTab('yaml')}
        onDelete={() => setDeleting(true)}
        onLogs={openLogs}
        onShell={openShell}
      />

      {deleted && (
        <p role="status" className="border-b bg-status-error/10 px-3 py-1.5 text-xs font-medium text-status-error">
          This object was deleted
        </p>
      )}
      {error && (
        <p role="alert" className="border-b px-3 py-1.5 text-xs text-status-error">
          {error.code === 'not_found' ? 'This object no longer exists.' : error.message}
        </p>
      )}

      <Tabs value={tab} onValueChange={setTab} className="min-h-0 flex-1 gap-0">
        <TabsList variant="line" className="w-full justify-start border-b px-2">
          <TabsTrigger value="overview" className="flex-none text-xs">
            Overview
          </TabsTrigger>
          <TabsTrigger value="yaml" className="flex-none text-xs">
            YAML
          </TabsTrigger>
          <TabsTrigger value="events" className="flex-none text-xs">
            Events
          </TabsTrigger>
          <TabsTrigger value="ai" className="flex-none text-xs">
            AI
          </TabsTrigger>
        </TabsList>
        <TabsContent value="overview" className="min-h-0 overflow-auto">
          {node && <NodeResourcesSection cluster={objRef.cluster} node={objRef.name} resources={nodeResources} />}
          {kindOverview ? (
            createElement(kindOverview, { paneId, objRef, object, onSelect: select })
          ) : (
            <Overview paneId={paneId} objRef={objRef} object={object} onSelect={select} />
          )}
        </TabsContent>
        {/* Mounted on first visit, then kept so unsaved edits survive switching tabs. */}
        {yamlOpened && (
          <TabsContent value="yaml" forceMount hidden={tab !== 'yaml'} className="flex min-h-0 flex-col">
            <Suspense fallback={<p className="p-3 text-xs text-muted-foreground">Loading editor…</p>}>
              <YamlEditor
                objRef={objRef}
                serverRV={resourceVersionOf(object)}
                deleted={deleted}
                readOnly={readOnly}
                onExplain={deleted ? undefined : explain}
              />
            </Suspense>
            {/* One AI pane at a time: the AI tab unmounts when it is not shown. */}
            {tab === 'yaml' && explaining && ai.run?.path !== undefined && (
              <section aria-label="Explanation" className="max-h-1/2 shrink-0 overflow-auto border-t">
                <div className="flex justify-end">
                  <Button variant="ghost" size="icon-xs" aria-label="Close explanation"
                    onClick={() => {
                      ai.stop()
                      setExplaining(false)
                    }}
                  >
                    <X />
                  </Button>
                </div>
                <AIThread thread={ai} onDiagnose={diagnose} onSelect={select} />
              </section>
            )}
          </TabsContent>
        )}
        <TabsContent value="events" className="min-h-0 overflow-auto">
          <EventsTab objRef={objRef} />
        </TabsContent>
        <TabsContent value="ai" className="min-h-0 overflow-auto">
          <AIThread thread={ai} onDiagnose={diagnose} onSelect={select} />
        </TabsContent>
      </Tabs>

      {deleting && (
        <ConfirmDeleteDialog
          open
          targets={[objRef]}
          production={production}
          readOnly={readOnly}
          onOpenChange={setDeleting}
        />
      )}
    </>
  )
}

function PanelHeader({
  title,
  subtitle,
  icon,
  children,
}: {
  title: string
  subtitle?: string
  /** Shown before the title: the accelerator icon of a node (spec §6.1). */
  icon?: ReactNode
  children?: ReactNode
}) {
  return (
    <div className="flex h-9 shrink-0 items-center gap-1.5 border-b px-3">
      {icon}
      <div className="min-w-0 flex-1 truncate text-xs">
        <span className="font-semibold" title={title}>
          {title}
        </span>
        {subtitle && <span className="ml-2 text-muted-foreground">{subtitle}</span>}
      </div>
      {children}
    </div>
  )
}
