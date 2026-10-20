import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ContainerState } from '@/transport/types'
import { containerColor, ContainerDots, containerSeverity } from './ContainerDots'

const c = (over: Partial<ContainerState>): ContainerState => ({
  name: 'x',
  init: false,
  state: 'running',
  ready: true,
  reason: '',
  exitCode: 0,
  restarts: 0,
  ...over,
})

describe('ContainerDots', () => {
  it('ContainerDots colours and order', () => {
    const containers: ContainerState[] = [
      c({ name: 'setup', init: true, state: 'terminated', ready: false, reason: 'Completed' }),
      c({ name: 'mesh', init: true, sidecar: true, state: 'running', ready: true }),
      c({ name: 'app', state: 'running', ready: true, restarts: 2 }),
      c({ name: 'slow', state: 'running', ready: false }),
      c({ name: 'pull', state: 'waiting', ready: false, reason: 'ImagePullBackOff' }),
      c({ name: 'boot', state: 'waiting', ready: false, reason: 'ContainerCreating' }),
      c({ name: 'crash', state: 'terminated', ready: false, reason: 'Error', exitCode: 1 }),
      c({ name: 'done', state: 'terminated', ready: false, reason: 'Completed', exitCode: 0 }),
    ]
    render(<ContainerDots containers={containers} />)
    const dots = screen.getAllByTestId('container-dot')
    expect(dots.map((d) => d.dataset.name)).toEqual(['setup', 'mesh', 'app', 'slow', 'pull', 'boot', 'crash', 'done'])
    expect(dots.map((d) => d.dataset.color)).toEqual(['grey', 'green', 'green', 'amber', 'red', 'amber', 'red', 'grey'])
    // Init containers are separated from the main ones by a divider.
    expect(screen.getAllByTestId('container-divider')).toHaveLength(1)
    const divider = screen.getByTestId('container-divider')
    expect(divider.previousElementSibling).toBe(dots[1])
    // The tooltip carries name, state, reason, exit code and restarts.
    expect(dots[6]).toHaveAttribute('title', 'crash: terminated (Error), exit code 1, 0 restarts')
    expect(dots[2]).toHaveAttribute('title', 'app: running, ready, 2 restarts')
  })

  it('colours every listed reason per spec §6.5', () => {
    for (const reason of ['CrashLoopBackOff', 'ImagePullBackOff', 'ErrImagePull', 'CreateContainerConfigError'])
      expect(containerColor(c({ state: 'waiting', ready: false, reason }))).toBe('red')
    for (const reason of ['ContainerCreating', 'PodInitializing'])
      expect(containerColor(c({ state: 'waiting', ready: false, reason }))).toBe('amber')
    // A running init container that is not a sidecar is still initialising.
    expect(containerColor(c({ init: true, state: 'running', ready: false }))).toBe('amber')
    expect(containerColor(c({ init: true, state: 'terminated', ready: false, exitCode: 0 }))).toBe('grey')
    expect(containerColor(c({ init: true, state: 'terminated', ready: false, exitCode: 2 }))).toBe('red')
    // Not reported yet (freshly scheduled): waiting, not done.
    expect(containerColor(c({ state: '', ready: false }))).toBe('amber')
  })

  it('a container without status reads as waiting (not reported)', () => {
    render(<ContainerDots containers={[c({ name: 'new', state: '', ready: false })]} />)
    const dot = screen.getByTestId('container-dot')
    expect(dot).toHaveAttribute('data-color', 'amber')
    expect(dot).toHaveAttribute('title', 'new: waiting (not reported), 0 restarts')
  })

  it('containerSeverity ranks red > amber > grey > green', () => {
    expect(containerSeverity([c({ state: 'running', ready: true })])).toBe(0)
    expect(containerSeverity([c({ state: 'terminated', exitCode: 0 })])).toBe(1)
    expect(containerSeverity([c({ state: 'running', ready: false }), c({})])).toBe(2)
    expect(containerSeverity([c({ state: 'waiting', reason: 'CrashLoopBackOff' }), c({ state: 'running', ready: false })])).toBe(3)
    expect(containerSeverity([])).toBe(-1)
  })

  it('has no divider without init containers', () => {
    render(<ContainerDots containers={[c({ name: 'a' })]} />)
    expect(screen.queryByTestId('container-divider')).toBeNull()
  })
})
