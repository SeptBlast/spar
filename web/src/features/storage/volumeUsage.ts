import type { UsageLevel } from '@/features/gpu/familyTokens'

/** A volume is filling up past 80% (amber) and nearly full past 90% (red). */
export function volumeLevel(fraction: number): UsageLevel {
  if (fraction > 0.9) return 'high'
  if (fraction > 0.8) return 'warn'
  return 'ok'
}

/** used/capacity, or -1 when there is nothing to divide. */
export function usedFraction(v: { usedBytes: number; capacityBytes: number } | undefined): number {
  return v && v.capacityBytes > 0 ? v.usedBytes / v.capacityBytes : -1
}
