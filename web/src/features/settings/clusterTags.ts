import type { ClusterInfo, ClusterTags } from '@/transport/types'

/** Whether the entry is bound to the context. */
export const boundTo = (tags: ClusterTags, file?: string, context?: string) => tags.file === file && tags.context === context

/**
 * keyByContext keys each entry by the ID its context has in the cluster list,
 * which can differ from the ID it was loaded under. An entry whose context is
 * not listed never takes another context's ID. Neither does one without a
 * binding: it was loaded as no context's, so a listed one came later.
 */
export function keyByContext(entries: Record<string, ClusterTags>, clusters: ClusterInfo[]): Record<string, ClusterTags> {
  const out: Record<string, ClusterTags> = {}
  const rest: [string, ClusterTags][] = []
  for (const [key, tags] of Object.entries(entries)) {
    const id = clusters.find((c) => boundTo(tags, c.file, c.name))?.id
    if (id !== undefined && !(id in out)) out[id] = tags
    else rest.push([key, tags])
  }
  for (const [key, tags] of rest) {
    let free = key
    for (let i = 1; free in out || clusters.some((c) => c.id === free); i++) {
      free = `unbound/${i}/${key}`
    }
    out[free] = tags
  }
  return out
}
