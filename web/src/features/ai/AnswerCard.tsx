import type { AIAnswer, ObjectRef } from '@/transport/types'

/** AnswerCard is a structured diagnosis; the objects it names are links. */
export function AnswerCard({ answer, onSelect }: { answer: AIAnswer; onSelect(ref: ObjectRef): void }) {
  return (
    <section aria-label="Diagnosis" className="space-y-2 rounded border p-3">
      <h3 className="font-semibold">Likely cause</h3>
      <p className="whitespace-pre-wrap">{answer.likelyCause}</p>
      {answer.evidence.length > 0 && (
        <>
          <h3 className="font-semibold">Evidence</h3>
          <ul className="list-disc space-y-1 pl-4">
            {answer.evidence.map((e, i) => (
              <li key={i}>
                {e.ref ? (
                  <button type="button" className="text-primary underline" onClick={() => onSelect(e.ref!)}>
                    {e.object}
                  </button>
                ) : (
                  e.object && <span className="font-medium">{e.object}</span>
                )}{' '}
                {e.text}
              </li>
            ))}
          </ul>
        </>
      )}
      {answer.nextSteps.length > 0 && (
        <>
          <h3 className="font-semibold">Next steps</h3>
          <ol className="list-decimal space-y-1 pl-4">
            {answer.nextSteps.map((s, i) => (
              <li key={i}>{s}</li>
            ))}
          </ol>
        </>
      )}
      {answer.patch && (
        <>
          <h3 className="font-semibold">Suggested patch (not applied)</h3>
          <pre tabIndex={0} className="overflow-auto rounded border bg-muted/30 p-2">
            {answer.patch}
          </pre>
        </>
      )}
    </section>
  )
}
