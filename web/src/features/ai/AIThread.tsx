import { Button } from '@/components/ui/button'
import type { ObjectRef } from '@/transport/types'
import { AnswerCard } from './AnswerCard'
import { PreviewDialog } from './PreviewDialog'
import type { useAIThread } from './useAIThread'

/** AIThread is the AI pane of an object. */
export function AIThread({
  thread,
  onDiagnose,
  onSelect,
}: {
  thread: ReturnType<typeof useAIThread>
  onDiagnose(): void
  onSelect(ref: ObjectRef): void
}) {
  const { run, inputTokens, outputTokens, cost } = thread
  const explained = run?.path
  const busy = run?.status === 'preparing' || run?.status === 'streaming'
  // The JSON block becomes the answer card; do not show it half written.
  const text = run?.status === 'streaming' && explained === undefined ? run.text.split('```json')[0] : run?.text
  return (
    <div className="space-y-2 p-3 text-xs">
      {!run && (
        <p className="text-muted-foreground">
          Diagnose asks your AI provider about this object. Nothing is sent until you press it.
        </p>
      )}
      {run?.status === 'preparing' && <p role="status">Gathering evidence…</p>}
      {text && <p className="whitespace-pre-wrap">{text}</p>}
      {run?.answer && <AnswerCard answer={run.answer} objRef={thread.ref} onSelect={onSelect} onDiscardFix={thread.dismissFix} />}
      {run?.status === 'streaming' && <p role="status">Waiting for the reply…</p>}
      {run?.status === 'stopped' && <p role="status">Stopped.</p>}
      {run?.status === 'error' && (
        <div role="alert" className="space-y-1 text-status-error">
          <p>{run.error}</p>
          {!run.refused && (
            <Button variant="outline" size="xs" onClick={explained === undefined ? onDiagnose : () => void thread.explain(explained)}>
              Retry
            </Button>
          )}
        </div>
      )}
      <div className="flex items-center gap-2">
        {busy ? (
          <Button variant="outline" size="xs" onClick={thread.stop}>
            Stop
          </Button>
        ) : (
          run?.status !== 'error' &&
          run?.status !== 'preview' && (
            <Button variant="outline" size="xs" onClick={onDiagnose}>
              {run && explained === undefined ? 'Diagnose again' : 'Diagnose this object'}
            </Button>
          )
        )}
        {(inputTokens > 0 || outputTokens > 0) && (
          <span className="text-muted-foreground">
            {inputTokens} tokens in · {outputTokens} out{cost !== null && ` · $${cost.toFixed(4)}`}
          </span>
        )}
      </div>
      {run?.status === 'preview' && run.preview && (
        <PreviewDialog preview={run.preview} onSend={() => void thread.confirm()} onCancel={thread.cancel} />
      )}
    </div>
  )
}
