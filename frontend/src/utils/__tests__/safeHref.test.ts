import { describe, it, expect } from 'vitest'

import { safeHref } from '../safeHref'

describe('safeHref', () => {
  it.each(['https://audio.example.com', 'http://recipes.example.com:8080/path?q=1'])(
    'returns %s unchanged when it uses http or https',
    (url) => {
      expect(safeHref(url)).toBe(url)
    }
  )

  it.each([
    'javascript:alert(1)',
    'JavaScript:alert(1)',
    'data:text/html,<script>alert(1)</script>',
    'ftp://files.example.com',
    'mailto:admin@example.com',
  ])('rejects the non-web scheme in %s', (url) => {
    expect(safeHref(url)).toBeNull()
  })

  it.each(['', 'not a url', '//relative.example.com', '/relative/path'])('rejects the unparseable or relative value %j', (url) => {
    expect(safeHref(url)).toBeNull()
  })
})
