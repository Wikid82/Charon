import { cn } from '../utils/cn'

import type { CSSProperties, ReactNode } from 'react'


interface HostIconBoxProps {
  /** Edge length in px. The box is always square. */
  size: number
  /** Background colour; omit to let `className` set it. */
  background?: string
  /** Text and glyph colour. */
  color?: string
  className?: string
  children?: ReactNode
}

/**
 * Decorative rounded square behind an icon. Content is clipped so a hostile glyph cannot paint outside the box.
 * The box is aria-hidden: the name beside every icon is the accessible label.
 */
export function HostIconBox({ size, background, color, className, children }: HostIconBoxProps) {
  const style: CSSProperties = { width: size, height: size, backgroundColor: background, color }
  return (
    <span
      aria-hidden="true"
      data-testid="host-icon-box"
      className={cn('inline-flex shrink-0 items-center justify-center overflow-hidden rounded-lg', className)}
      style={style}
    >
      {children}
    </span>
  )
}
