/** Colours used when a Lucide icon has no valid colour. Matches the picker defaults. */
export const DEFAULT_LUCIDE_FG = '#ffffff'
export const DEFAULT_LUCIDE_BG = '#4f46e5'

/** A six-digit lowercase hex colour, the only colour form the server stores. */
const HEX_COLOR = /^#[0-9a-f]{6}$/

/**
 * Returns the value as a lowercase `#rrggbb` colour, or the fallback when it is not one. Used before any colour
 * reaches React's style object, so a hostile value never becomes CSS.
 * @param value - Colour from the API or a colour input
 * @param fallback - Colour to use when value is not a six-digit hex colour
 */
export function colorOrDefault(value: string | undefined | null, fallback: string): string {
  const normalized = (value ?? '').trim().toLowerCase()
  return HEX_COLOR.test(normalized) ? normalized : fallback
}

/** WCAG relative luminance of a six-digit hex colour. */
function relativeLuminance(hex: string): number {
  const channels = [1, 3, 5].map((offset) => parseInt(hex.slice(offset, offset + 2), 16) / 255)
  const [r, g, b] = channels.map((c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

/**
 * WCAG contrast ratio between two six-digit hex colours, from 1 (identical) to 21 (black on white).
 * @param a - First colour, `#rrggbb`
 * @param b - Second colour, `#rrggbb`
 */
export function contrastRatio(a: string, b: string): number {
  const [light, dark] = [relativeLuminance(a), relativeLuminance(b)].sort((x, y) => y - x)
  return (light + 0.05) / (dark + 0.05)
}

/** Below this ratio the picker shows a hint that the two colours may be hard to tell apart (WCAG 3:1). */
export const LOW_CONTRAST_THRESHOLD = 3
