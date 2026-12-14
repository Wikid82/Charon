/** Matches a pictographic character, a regional-indicator flag letter or a keycap sequence. */
const EMOJI_LIKE = /\p{Extended_Pictographic}|\p{Regional_Indicator}|[0-9#*]\uFE0F?\u20E3/u

/**
 * Returns the first user-perceived character (grapheme cluster) of a string, so a flag, a skin-toned emoji or a ZWJ
 * family is kept whole. Returns an empty string for blank input.
 * @param value - Text typed or pasted by the user
 */
export function firstGrapheme(value: string): string {
  const segments = new Intl.Segmenter(undefined, { granularity: 'grapheme' }).segment(value)
  const first = segments[Symbol.iterator]().next()
  return first.done ? '' : first.value.segment
}

/**
 * Loose client-side check that a single grapheme looks like an emoji. The server re-validates every value, so this
 * only gives early feedback.
 * @param grapheme - One grapheme cluster
 */
export function isLikelyEmoji(grapheme: string): boolean {
  return grapheme.length > 0 && EMOJI_LIKE.test(grapheme)
}
