import { describe, expect, it } from 'vitest'
import { webURL } from './links'

describe('webURL', () => {
  it.each([
    ['https://example.com/a?b=1#c', 'https://example.com/a?b=1#c'],
    ['HTTP://Example.com', 'http://example.com/'],
    // Look-alike hosts are shown in their punycode form.
    ['https://еxample.com/', 'https://xn--xample-2of.com/'],
  ])('allows %s', (uri, want) => {
    expect(webURL(uri)).toBe(want)
  })

  it.each([
    'file:///etc/passwd',
    'javascript:alert(1)',
    'data:text/html,<script>1</script>',
    'ssh://host',
    'x-apple.systempreferences:com.apple.preference',
    'mailto:a@b.c',
    '/relative/path',
    'not a url',
    '',
  ])('refuses %j', (uri) => {
    expect(webURL(uri)).toBeNull()
  })
})
