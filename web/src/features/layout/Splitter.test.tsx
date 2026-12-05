import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { Splitter } from './Splitter'

function Harness({ onCollapse }: { onCollapse?: () => void }) {
  const [v, setV] = useState(300)
  return (
    <>
      <Splitter label="Resize details" orientation="vertical" reverse min={200} max={340} value={v} onChange={setV} onCollapse={onCollapse} />
      <output>{v}</output>
    </>
  )
}

const value = () => Number(screen.getByRole('status').textContent)

describe('Splitter', () => {
  it('splitter is keyboard accessible', async () => {
    const onCollapse = vi.fn()
    render(<Harness onCollapse={onCollapse} />)
    const sep = screen.getByRole('separator', { name: 'Resize details' })
    expect(sep).toHaveAttribute('aria-orientation', 'vertical')
    expect(sep).toHaveAttribute('aria-valuemin', '200')
    expect(sep).toHaveAttribute('aria-valuemax', '340')
    expect(sep).toHaveAttribute('aria-valuenow', '300')
    sep.focus()
    // reverse: the panel is after the splitter, so ArrowLeft grows it.
    await userEvent.keyboard('{ArrowLeft}')
    expect(value()).toBe(316)
    await userEvent.keyboard('{ArrowRight}{ArrowRight}')
    expect(value()).toBe(284)
    await userEvent.keyboard('{Enter}')
    expect(onCollapse).toHaveBeenCalledOnce()
  })

  it('clamps to min and max', async () => {
    render(<Harness />)
    const sep = screen.getByRole('separator')
    sep.focus()
    await userEvent.keyboard('{ArrowLeft}{ArrowLeft}{ArrowLeft}{ArrowLeft}')
    expect(value()).toBe(340)
    await userEvent.keyboard('{End}')
    expect(value()).toBe(200)
    await userEvent.keyboard('{Home}')
    expect(value()).toBe(340)
  })

  it('drags with the pointer', () => {
    render(<Harness />)
    const sep = screen.getByRole('separator')
    sep.setPointerCapture = () => {}
    fireEvent.pointerDown(sep, { clientX: 500, pointerId: 1 })
    fireEvent.pointerMove(sep, { clientX: 480, pointerId: 1 })
    expect(value()).toBe(320)
    fireEvent.pointerMove(sep, { clientX: 900, pointerId: 1 })
    expect(value()).toBe(200)
    fireEvent.pointerUp(sep, { pointerId: 1 })
    fireEvent.pointerMove(sep, { clientX: 400, pointerId: 1 })
    expect(value()).toBe(200)
  })
})
