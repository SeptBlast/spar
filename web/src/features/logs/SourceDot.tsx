import { cn } from '@/lib/utils'
import { sourceColor } from './sourceColor'

/**
 * SourceDot marks a log source with its colour. The name beside it stays in
 * the theme's text colour: the source colours are too faint for small text.
 */
export function SourceDot({ source, className }: { source: string; className?: string }) {
  return <span aria-hidden className={cn('size-2 rounded-full', className)} style={{ background: sourceColor(source) }} />
}
