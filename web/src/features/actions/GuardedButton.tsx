import type { ComponentProps } from 'react'
import { Button } from '@/components/ui/button'
import { READ_ONLY_TOOLTIP } from './useClusterGuards'

type GuardedButtonProps = ComponentProps<typeof Button> & {
  /** Disable the control and explain why: the cluster is read-only. */
  readOnly: boolean
  /** Disable the control for another reason, shown the same way. */
  reason?: string
}

/**
 * GuardedButton is a mutate control. On a read-only cluster it is disabled
 * and its wrapper carries the "Cluster is read-only" tooltip (a disabled
 * button gets no pointer events, so the title sits on the wrapper).
 */
export function GuardedButton({ readOnly, reason, disabled, ...props }: GuardedButtonProps) {
  const why = readOnly ? READ_ONLY_TOOLTIP : reason
  return (
    <span className="inline-flex" title={why}>
      <Button {...props} disabled={why !== undefined || disabled} />
    </span>
  )
}
