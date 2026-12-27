import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { useAppSettings } from './appSettings'
import { ConfigErrorBanner } from './ConfigErrorNotice'

const BASE = { logBufferLines: 100_000, metricsPollSeconds: 30 }
const MESSAGE = 'a copy was kept at /home/u/.spar/config.yaml.invalid-20260101T000000Z-1.'

beforeEach(() => {
  useAppSettings.setState(useAppSettings.getInitialState(), true)
})

describe('ConfigErrorBanner', () => {
  it('stays hidden when config.yaml loaded', () => {
    useAppSettings.getState().apply(BASE)
    render(<ConfigErrorBanner />)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('warns that tags are not applied until dismissed', async () => {
    useAppSettings.getState().apply({ ...BASE, configError: MESSAGE })
    const { unmount } = render(<ConfigErrorBanner />)
    expect(screen.getByRole('alert')).toHaveTextContent('read-only/production tags are not applied')
    expect(screen.getByRole('alert')).toHaveTextContent(MESSAGE)

    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
    // Dismissal lasts for this run of the app, across remounts.
    unmount()
    render(<ConfigErrorBanner />)
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
