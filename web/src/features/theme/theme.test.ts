import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { type Theme, useApplyTheme, useTheme } from './theme'

/** A prefers-color-scheme media query the test can flip like the OS does. */
function fakeColorScheme() {
  const listeners = new Set<() => void>()
  const mq = {
    matches: false,
    addEventListener: (_: string, l: () => void) => listeners.add(l),
    removeEventListener: (_: string, l: () => void) => listeners.delete(l),
  }
  vi.spyOn(window, 'matchMedia').mockImplementation(() => mq as unknown as MediaQueryList)
  return (dark: boolean) =>
    act(() => {
      mq.matches = dark
      for (const l of listeners) l()
    })
}

const isDark = () => document.documentElement.classList.contains('dark')

describe('useApplyTheme', () => {
  let setOSDark: (dark: boolean) => void
  const choose = (theme: Theme) => act(() => useTheme.getState().setTheme(theme))

  beforeEach(() => {
    useTheme.setState({ theme: 'system' })
    document.documentElement.classList.remove('dark')
    setOSDark = fakeColorScheme()
  })
  afterEach(() => vi.restoreAllMocks())

  it('follows the OS color scheme live while the theme is system', () => {
    renderHook(() => useApplyTheme())
    expect(isDark()).toBe(false)
    setOSDark(true)
    expect(isDark()).toBe(true)
    setOSDark(false)
    expect(isDark()).toBe(false)
  })

  it('ignores the OS while the theme is pinned, and follows it again on system', () => {
    renderHook(() => useApplyTheme())
    choose('light')
    setOSDark(true)
    expect(isDark()).toBe(false)
    choose('dark')
    setOSDark(false)
    expect(isDark()).toBe(true)
    choose('system')
    expect(isDark()).toBe(false)
    setOSDark(true)
    expect(isDark()).toBe(true)
  })
})
