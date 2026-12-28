import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { useAppSettings } from './appSettings'
import { ConfigWarningsNotice } from './ConfigWarningsNotice'

const BASE = { logBufferLines: 100_000, metricsPollSeconds: 30 }

beforeEach(() => {
  useAppSettings.setState(useAppSettings.getInitialState(), true)
})

describe('ConfigWarningsNotice', () => {
  it('stays hidden without warnings', () => {
    useAppSettings.getState().apply({ ...BASE, configWarnings: [] })
    render(<ConfigWarningsNotice />)
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('counts the warnings once per launch, until dismissed', async () => {
    useAppSettings.getState().apply({ ...BASE, configWarnings: ['a', 'b'] })
    const { unmount } = render(<ConfigWarningsNotice />)
    expect(screen.getByRole('status')).toHaveTextContent('config.yaml has 2 warnings, see Settings')

    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    unmount()
    render(<ConfigWarningsNotice />)
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('uses the singular for one warning', () => {
    useAppSettings.getState().apply({ ...BASE, configWarnings: ['a'] })
    render(<ConfigWarningsNotice />)
    expect(screen.getByRole('status')).toHaveTextContent('config.yaml has 1 warning, see Settings')
  })
})
