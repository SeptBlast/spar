import { isMap, isScalar, isSeq, parseDocument } from 'yaml'

/**
 * yamlPathAt is the path of the field at offset of a YAML document, such as
 * spec.containers[0].image, and "" where there is no field.
 */
export function yamlPathAt(text: string, offset: number): string {
  let node: unknown = parseDocument(text).contents
  let path = ''
  // The field at offset is the last one that starts at or before it.
  for (;;) {
    if (isMap(node)) {
      const pair = node.items.findLast((p) => isScalar(p.key) && p.key.range![0] <= offset)
      if (!pair || !isScalar(pair.key)) return path
      const key = String(pair.key.value)
      if (/[.[\]"]/.test(key)) path += `[${JSON.stringify(key)}]`
      else path += path ? `.${key}` : key
      node = pair.value
    } else if (isSeq(node)) {
      const i = node.items.findLastIndex((item) => (item as { range?: number[] }).range![0] <= offset)
      if (i < 0) return path
      path += `[${i}]`
      node = node.items[i]
    } else {
      return path
    }
  }
}
