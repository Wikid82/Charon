/**
 * Returns the URL when it is an absolute http or https address, otherwise null. Used before a server-supplied
 * launch address becomes a link, so a javascript: or other scheme never reaches an href (defense in depth).
 * @param url - Candidate launch address
 */
export function safeHref(url: string): string | null {
  try {
    const { protocol } = new URL(url)
    return protocol === 'http:' || protocol === 'https:' ? url : null
  } catch {
    return null
  }
}
