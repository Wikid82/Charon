import { describe, expect, it } from 'vitest'

import { formatLegacyImageEndDate } from './legacyImageEndDate'

describe('formatLegacyImageEndDate', () => {
  it('formats the end date in English as a long date', () => {
    expect(formatLegacyImageEndDate('en')).toBe('March 31, 2027')
  })

  it('formats the end date in the requested locale', () => {
    expect(formatLegacyImageEndDate('de')).toBe('31. März 2027')
  })

  it('does not depend on a negative-offset zone, which would show March 30', () => {
    // Guards the premise: the same instant read in Los Angeles is still March 30, so UTC formatting is what keeps it on March 31.
    const instant = new Date('2027-03-31T00:00:00Z')
    const losAngeles = new Intl.DateTimeFormat('en', {
      dateStyle: 'long',
      timeZone: 'America/Los_Angeles',
    }).format(instant)
    expect(losAngeles).toBe('March 30, 2027')
    expect(formatLegacyImageEndDate('en')).toBe('March 31, 2027')
  })
})
