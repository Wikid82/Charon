import { safeHref } from '../utils/safeHref'
import HostIconGlyph from './HostIconGlyph'

import type { AccessibleHost } from '../api/launcher'

export interface LauncherTileProps {
  host: AccessibleHost
}

/**
 * One app on the launcher: the icon above the host's name. The name is the link text, so the icon is hidden from
 * assistive technology. A launch address that is not http(s) renders as plain, unlinked content.
 */
export default function LauncherTile({ host }: LauncherTileProps) {
  const href = safeHref(host.url)
  const content = (
    <>
      <span aria-hidden="true" className="flex shrink-0 items-center justify-center">
        <HostIconGlyph icon={host.icon} size={64} name={host.name} />
      </span>
      <span className="line-clamp-2 w-full break-words text-center text-sm font-medium text-gray-900 dark:text-white">
        {host.name}
      </span>
    </>
  )

  const tileClass =
    'flex h-full flex-col items-center gap-3 rounded-xl border border-gray-200 bg-white p-4 dark:border-gray-700 dark:bg-gray-800'

  if (href === null) {
    return <div className={`${tileClass} opacity-60`}>{content}</div>
  }

  return (
    <a
      href={href}
      className={`${tileClass} transition-colors hover:border-blue-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-blue-500`}
    >
      {content}
    </a>
  )
}
