import { DynamicIcon, iconNames, type IconName } from 'lucide-react/dynamic'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { filterIconNames, SYMBOL_RESULT_LIMIT } from '../utils/lucideNames'

/** Lucide renders nothing while its icon module loads. */
const renderNothing = () => null

const GRID_ICON_SIZE = 20

interface LucideSymbolGridProps {
  /** Search text; blank shows a prompt instead of symbols. */
  query: string
  /** Currently chosen icon name, if any. */
  selected: string | null
  onSelect: (name: string) => void
}

/**
 * Searchable grid of bundled Lucide icons for the picker's Symbol tab. It is lazy-loaded with that tab, so the
 * icon list is fetched only when an admin opens it.
 */
export default function LucideSymbolGrid({ query, selected, onSelect }: LucideSymbolGridProps) {
  const { t } = useTranslation()
  const matches = useMemo(() => filterIconNames(iconNames, query), [query])
  const trimmed = query.trim()

  if (trimmed === '') {
    return <p className="text-sm text-gray-400">{t('proxyHosts.icon.symbolPrompt')}</p>
  }
  if (matches.length === 0) {
    return <p className="text-sm text-gray-400">{t('proxyHosts.icon.symbolNoMatch', { query: trimmed })}</p>
  }

  return (
    <div>
      <ul className="grid grid-cols-6 gap-2 sm:grid-cols-8">
        {matches.map((name) => (
          <li key={name}>
            <button
              type="button"
              aria-label={name}
              aria-pressed={selected === name}
              onClick={() => onSelect(name)}
              className={`flex h-10 w-full items-center justify-center rounded-md border focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-blue-500 ${
                selected === name ? 'border-blue-500 bg-blue-500/10' : 'border-gray-700 hover:bg-gray-800'
              }`}
            >
              <DynamicIcon name={name as IconName} size={GRID_ICON_SIZE} aria-hidden={true} fallback={renderNothing} />
            </button>
          </li>
        ))}
      </ul>
      {matches.length === SYMBOL_RESULT_LIMIT && (
        <p className="mt-2 text-xs text-gray-400">{t('proxyHosts.icon.symbolLimit', { count: SYMBOL_RESULT_LIMIT })}</p>
      )}
    </div>
  )
}
