import { LEGACY_IMAGE_END_DATE } from '../constants/links'

/**
 * Formats {@link LEGACY_IMAGE_END_DATE} for the given locale. The date is
 * formatted in UTC so a negative-offset zone cannot shift it to the day before.
 */
export function formatLegacyImageEndDate(locale: string): string {
  return new Intl.DateTimeFormat(locale, { dateStyle: 'long', timeZone: 'UTC' }).format(
    new Date(`${LEGACY_IMAGE_END_DATE}T00:00:00Z`)
  )
}
