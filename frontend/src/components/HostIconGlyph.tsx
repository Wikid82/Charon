import { lazy, Suspense, useState, type ReactNode } from 'react'

import { firstGrapheme } from '../utils/emoji'
import { colorOrDefault, DEFAULT_LUCIDE_BG, DEFAULT_LUCIDE_FG } from '../utils/hostIconColors'
import { HostIconBox } from './HostIconBox'

import type { IconView } from '../api/hostIconTypes'

const LucideGlyph = lazy(() => import('./LucideGlyph'))

/** Only same-origin host icon paths are rendered as images (defense in depth; the server builds these URLs). */
const HOST_ICON_PATH_PREFIX = '/api/v1/auth/host-icons/'

export interface HostIconGlyphProps {
  /** The host's icon, or null/undefined when it has none. */
  icon: IconView | null | undefined
  /** Edge length in px: 64 on the launcher, 40 in the picker, 24 on uptime cards. */
  size: number
  /** Host name; its first letter is the default fallback. */
  name?: string
  /** Shown for a missing icon, a failed image or an unknown Lucide name. Omit for the letter; pass null for nothing. */
  fallback?: ReactNode
}

/** Neutral square with the first letter of the name, used when there is no usable icon. */
function LetterFallback({ name, size }: { name: string; size: number }) {
  const letter = firstGrapheme(name.trim()).toUpperCase()
  return (
    <HostIconBox size={size} className="bg-gray-100 font-semibold text-gray-700 dark:bg-gray-700 dark:text-gray-100">
      <span style={{ fontSize: Math.round(size * 0.45), lineHeight: 1 }}>{letter}</span>
    </HostIconBox>
  )
}

/**
 * Draws a host icon from any of its four sources. Image sources are <img> tags, Lucide icons come from the bundle,
 * and emoji are React text. Nothing here uses dangerouslySetInnerHTML or builds an import path from user text.
 */
export default function HostIconGlyph({ icon, size, name = '', fallback }: HostIconGlyphProps) {
  const [failedUrl, setFailedUrl] = useState<string | null>(null)
  const fallbackNode = fallback === undefined ? <LetterFallback name={name} size={size} /> : fallback

  if (!icon) {
    return <>{fallbackNode}</>
  }

  switch (icon.source) {
    case 'selfhst':
    case 'upload': {
      if (!icon.url.startsWith(HOST_ICON_PATH_PREFIX) || failedUrl === icon.url) {
        return <>{fallbackNode}</>
      }
      return (
        <img
          src={icon.url}
          alt=""
          width={size}
          height={size}
          loading="lazy"
          data-testid="host-icon-image"
          className="max-w-none shrink-0 rounded-lg object-contain"
          onError={() => setFailedUrl(icon.url)}
        />
      )
    }
    case 'lucide':
      return (
        <Suspense fallback={<HostIconBox size={size} background={colorOrDefault(icon.bg_color, DEFAULT_LUCIDE_BG)} />}>
          <LucideGlyph
            name={icon.lucide_name}
            fg={colorOrDefault(icon.fg_color, DEFAULT_LUCIDE_FG)}
            bg={colorOrDefault(icon.bg_color, DEFAULT_LUCIDE_BG)}
            size={size}
            fallback={fallbackNode}
          />
        </Suspense>
      )
    case 'emoji':
      return (
        <HostIconBox size={size} className="bg-gray-100 dark:bg-gray-700">
          <span aria-hidden="true" className="whitespace-nowrap" style={{ fontSize: Math.round(size * 0.7), lineHeight: 1 }}>
            {icon.emoji}
          </span>
        </HostIconBox>
      )
    default:
      return <>{fallbackNode}</>
  }
}
