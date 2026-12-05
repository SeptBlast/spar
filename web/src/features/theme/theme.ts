import { useEffect } from 'react'
import { create } from 'zustand'

export type Theme = 'light' | 'dark' | 'system'

export const THEMES: Theme[] = ['light', 'dark', 'system']

/** UI text size as a multiple of the 16px root size. */
export const FONT_SCALE_MIN = 0.8
export const FONT_SCALE_MAX = 1.5
export const FONT_SCALE_STEP = 0.1

const clampScale = (v: number) =>
  Number.isFinite(v) ? Math.round(Math.min(FONT_SCALE_MAX, Math.max(FONT_SCALE_MIN, v)) * 10) / 10 : 1

export const useTheme = create<{
  theme: Theme
  setTheme(t: Theme): void
  /** Text size multiplier (1 = default); every rem-based size follows it. */
  fontScale: number
  setFontScale(v: number): void
  /** Step the text size: +1 larger, -1 smaller, 0 reset. */
  zoom(dir: 1 | -1 | 0): void
}>()((set, get) => ({
  theme: 'system',
  setTheme: (theme) => set({ theme }),
  fontScale: 1,
  setFontScale: (v) => set({ fontScale: clampScale(v) }),
  zoom: (dir) => set({ fontScale: dir === 0 ? 1 : clampScale(get().fontScale + dir * FONT_SCALE_STEP) }),
}))

/**
 * useApplyTheme puts the `dark` class on <html> for the chosen theme
 * ('system' follows prefers-color-scheme live) and sets the root font size
 * from the text size setting, so the whole UI (rem units) scales with it.
 */
export function useApplyTheme() {
  const theme = useTheme((s) => s.theme)
  const fontScale = useTheme((s) => s.fontScale)
  useEffect(() => {
    const mq = window.matchMedia('(prefers-color-scheme: dark)')
    const apply = () => document.documentElement.classList.toggle('dark', theme === 'dark' || (theme === 'system' && mq.matches))
    apply()
    if (theme !== 'system') return
    mq.addEventListener('change', apply)
    return () => mq.removeEventListener('change', apply)
  }, [theme])
  useEffect(() => {
    document.documentElement.style.fontSize = fontScale === 1 ? '' : `${16 * fontScale}px`
  }, [fontScale])
}
