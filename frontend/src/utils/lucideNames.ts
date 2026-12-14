/** Maximum symbols shown in the picker grid. At this size no virtualisation is needed. */
export const SYMBOL_RESULT_LIMIT = 60

/**
 * Filters Lucide icon names for the symbol picker. Matches substrings of the kebab-case name, treating `-` as a
 * space, so "gift card" finds "gift-card". Returns at most SYMBOL_RESULT_LIMIT names.
 * @param names - All bundled icon names
 * @param query - Search text as typed
 */
export function filterIconNames(names: readonly string[], query: string): string[] {
  const needle = query.trim().toLowerCase().replace(/-/g, ' ')
  if (needle === '') {
    return []
  }
  const matches: string[] = []
  for (const name of names) {
    if (name.replace(/-/g, ' ').includes(needle)) {
      matches.push(name)
      if (matches.length === SYMBOL_RESULT_LIMIT) {
        break
      }
    }
  }
  return matches
}
