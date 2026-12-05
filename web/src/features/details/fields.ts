import { LAST_APPLIED } from './useObjectSubscription'

/** Helpers to read an untyped Kubernetes object map safely. */

export type Obj = Record<string, unknown>

export function record(v: unknown): Obj {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Obj) : {}
}

export function list(v: unknown): Obj[] {
  return Array.isArray(v) ? v.map(record) : []
}

export function str(v: unknown): string {
  return typeof v === 'string' ? v : v === undefined || v === null ? '' : String(v)
}

export function strings(v: unknown): string[] {
  return Array.isArray(v) ? v.map(str) : []
}

/** num reads a number field, or `fallback` when it is absent. */
export function num(v: unknown, fallback: number): number {
  return typeof v === 'number' && Number.isFinite(v) ? v : fallback
}

/** stringMap is a map's entries as strings, sorted by key. */
export function stringMap(v: unknown): [string, string][] {
  return Object.entries(record(v))
    .map(([k, val]) => [k, str(val)] as [string, string])
    .sort(([a], [b]) => a.localeCompare(b))
}

/**
 * visibleAnnotations is an object's annotations without kubectl's
 * last-applied-configuration (a full copy of the manifest: noise for every
 * kind, and values for a Secret).
 */
export function visibleAnnotations(meta: Obj): [string, string][] {
  return stringMap(meta.annotations).filter(([k]) => k !== LAST_APPLIED)
}
