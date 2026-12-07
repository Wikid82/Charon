import { describe, it, expect } from 'vitest'

import { firstGrapheme, isLikelyEmoji } from '../emoji'
import { contrastRatio, colorOrDefault, DEFAULT_LUCIDE_BG, DEFAULT_LUCIDE_FG } from '../hostIconColors'
import { filterIconNames, SYMBOL_RESULT_LIMIT } from '../lucideNames'

describe('colorOrDefault', () => {
  it('keeps a six-digit hex colour and lowercases it', () => {
    expect(colorOrDefault('#7C3AED', DEFAULT_LUCIDE_BG)).toBe('#7c3aed')
  })

  it.each(['red', '#fff', '#7c3aed00', 'red;background:url(x)', '#zzzzzz', '', null, undefined])(
    'replaces malformed value %j with the default',
    (value) => {
      expect(colorOrDefault(value, DEFAULT_LUCIDE_FG)).toBe(DEFAULT_LUCIDE_FG)
    }
  )
})

describe('contrastRatio', () => {
  it('is 21 for black on white and 1 for identical colours', () => {
    expect(contrastRatio('#000000', '#ffffff')).toBeCloseTo(21, 5)
    expect(contrastRatio('#4f46e5', '#4f46e5')).toBeCloseTo(1, 5)
  })

  it('is symmetric and below 3 for near-white pairs', () => {
    expect(contrastRatio('#ffffff', '#fefefe')).toBeCloseTo(contrastRatio('#fefefe', '#ffffff'), 10)
    expect(contrastRatio('#ffffff', '#fefefe')).toBeLessThan(3)
  })
})

describe('firstGrapheme', () => {
  it('keeps only the first emoji of several', () => {
    expect(firstGrapheme('🎁🎁')).toBe('🎁')
  })

  it('keeps a flag, a ZWJ family and a skin-toned emoji whole', () => {
    expect(firstGrapheme('🇩🇪🇫🇷')).toBe('🇩🇪')
    expect(firstGrapheme('👨‍👩‍👧')).toBe('👨‍👩‍👧')
    expect(firstGrapheme('👍🏽x')).toBe('👍🏽')
  })

  it('returns an empty string for blank input', () => {
    expect(firstGrapheme('')).toBe('')
  })
})

describe('isLikelyEmoji', () => {
  it.each(['🎁', '🇩🇪', '1️⃣', '#️⃣'])('accepts %s', (value) => {
    expect(isLikelyEmoji(value)).toBe(true)
  })

  it.each(['a', '<script>', 'x\u202E', ''])('rejects %j', (value) => {
    expect(isLikelyEmoji(value)).toBe(false)
  })
})

describe('filterIconNames', () => {
  const names = ['gift', 'gift-card', 'house', 'server', 'shopping-bag']

  it('matches substrings with hyphens read as spaces', () => {
    expect(filterIconNames(names, 'gift card')).toEqual(['gift-card'])
    expect(filterIconNames(names, 'BAG')).toEqual(['shopping-bag'])
  })

  it('returns nothing for blank input', () => {
    expect(filterIconNames(names, '   ')).toEqual([])
  })

  it('caps the results', () => {
    const many = Array.from({ length: SYMBOL_RESULT_LIMIT + 10 }, (_, i) => `icon-${i}`)
    expect(filterIconNames(many, 'icon')).toHaveLength(SYMBOL_RESULT_LIMIT)
  })
})
