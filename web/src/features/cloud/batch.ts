import type { CloudCluster } from '@/transport/types'

// The limits of the native confirmation dialog (internal/core/cloud.go):
// entries, and rows of 80 characters.
const MAX_ENTRIES = 25
const MAX_ROWS = 40
const ROW_WIDTH = 80
// The introduction and the new kubeconfig source.
const FIXED_ROWS = 6

const rows = (text: string) => 1 + Math.floor(text.length / ROW_WIDTH)

/**
 * nextBatch is as many of the clusters, in order, as one confirmation can show:
 * what Select all ticks. It estimates the dialog's text; core has the last word.
 */
export function nextBatch(clusters: CloudCluster[]): CloudCluster[] {
  const out: CloudCluster[] = []
  const sections = new Set<string>()
  let used = FIXED_ROWS
  for (const c of clusters) {
    const changes = c.changes?.length ? `: ${c.changes.join('; ')}` : ''
    // A blank line and a title for each new section of the dialog.
    const section = c.state === 'new' ? `add ${c.provider} ${c.scope}` : 'update'
    used += rows(`"${c.context}"${changes}`) + (sections.has(section) ? 0 : 2)
    sections.add(section)
    if (out.length > 0 && (used > MAX_ROWS || out.length === MAX_ENTRIES)) break
    out.push(c)
  }
  return out
}
