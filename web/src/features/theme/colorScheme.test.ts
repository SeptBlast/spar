import { expect, it } from 'vitest'
import css from '../../styles.css?raw'

// Native controls (select, scrollbars) take their colours from color-scheme, not from the tokens.
it.each([
  [':root', 'light'],
  ['.dark', 'dark'],
])('%s declares color-scheme %s', (block, scheme) => {
  const start = css.indexOf(`\n${block} {`)
  expect(css.slice(start, css.indexOf('}', start))).toContain(`color-scheme: ${scheme};`)
})
