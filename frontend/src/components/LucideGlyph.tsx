import { DynamicIcon, iconNames, type IconName } from 'lucide-react/dynamic'

import { HostIconBox } from './HostIconBox'

import type { ReactNode } from 'react'


/** Lucide glyph is drawn at this share of the box edge. */
const GLYPH_SCALE = 0.6

/** Lucide renders nothing while its icon module loads. The box stays visible, so there is no layout shift. */
const renderNothing = () => null

/** True when the name is one of the bundled Lucide icons. Used as a lookup key only, never as a path or URL. */
function isIconName(name: string): name is IconName {
  return (iconNames as readonly string[]).includes(name)
}

interface LucideGlyphProps {
  /** Lucide icon name from the stored icon. */
  name: string
  /** Glyph colour, already validated as `#rrggbb`. */
  fg: string
  /** Box colour, already validated as `#rrggbb`. */
  bg: string
  size: number
  /** Rendered in place of the glyph when the name is not a bundled icon. */
  fallback: ReactNode
}

/**
 * The Lucide branch of HostIconGlyph. It is lazy-loaded so the ~150 KB dynamic icon map is fetched only on pages
 * that show a Lucide icon (see vite.config.ts `isLazyLucide`).
 */
export default function LucideGlyph({ name, fg, bg, size, fallback }: LucideGlyphProps) {
  if (!isIconName(name)) {
    return <>{fallback}</>
  }
  return (
    <HostIconBox size={size} background={bg} color={fg}>
      <DynamicIcon name={name} size={Math.round(size * GLYPH_SCALE)} aria-hidden={true} fallback={renderNothing} />
    </HostIconBox>
  )
}
