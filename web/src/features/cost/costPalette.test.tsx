import { act, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { CommandPalette } from '@/features/palette/CommandPalette'
import { usePanes } from '@/state/panes'
import { renderWithSpar } from '@/test/spar'

// cmdk scrolls the active item into view; jsdom has no layout.
beforeAll(() => {
  Element.prototype.scrollIntoView = () => {}
})
afterAll(() => {
  delete (Element.prototype as Partial<Element>).scrollIntoView
})

describe('palette', () => {
  it('opens the Cost view of the focused cluster', async () => {
    const nop = () => {}
    const { clusters } = await renderWithSpar(
      <CommandPalette open onOpenChange={nop} onToggleDebug={nop} onOpenSettings={nop} onCompare={nop} onCompareWith={nop} />,
      { ListResourceTypes: async () => [] },
    )
    await act(() => clusters.getState().connect('c1'))
    await userEvent.click(await screen.findByRole('option', { name: /^Cost/ }))
    expect(usePanes.getState().panes[0]).toMatchObject({ view: 'cost', cluster: 'c1' })
  })
})
