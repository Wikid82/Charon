import { isAxiosError } from 'axios'
import { lazy, Suspense, useId, useState, type ChangeEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { useIconLibrarySearch } from '../hooks/useHostIcon'
import { firstGrapheme, isLikelyEmoji } from '../utils/emoji'
import { contrastRatio, DEFAULT_LUCIDE_BG, DEFAULT_LUCIDE_FG, LOW_CONTRAST_THRESHOLD } from '../utils/hostIconColors'
import HostIconGlyph from './HostIconGlyph'
import { Button } from './ui/Button'

import type { IconView } from '../api/hostIconTypes'
import type { PendingIcon } from './HostIconPicker'

const LucideSymbolGrid = lazy(() => import('./LucideSymbolGrid'))

/** Upload size limit mirrored from the server. The server is the authority; this is a fast path. */
const MAX_UPLOAD_BYTES = 512 * 1024
/** Image types the server accepts. SVG is refused by the server by content, not only here. */
const ACCEPTED_UPLOAD_TYPES: readonly string[] = ['image/png', 'image/jpeg', 'image/webp']
/** Scheme every imported link must use. The server enforces this too; the check here only spares a wasted request. */
const HTTPS_PREFIX = 'https://'
/** Preset swatches from the app's Tailwind palette, used for both colour fields. */
const SWATCHES = ['#ffffff', '#000000', '#4f46e5', '#7c3aed', '#db2777', '#dc2626', '#16a34a', '#2563eb'] as const
/** Size of the live preview tile in the Symbol and Emoji tabs. */
const PREVIEW_SIZE = 64
/** HTTP status the server returns when the selfh.st library cannot be reached. */
const LIBRARY_UNAVAILABLE_STATUS = 503
const INPUT_CLASS =
  'w-full rounded-lg border border-gray-700 bg-gray-900 px-4 py-2 text-white focus:outline-none focus:ring-2 focus:ring-blue-500'

/** Searches the selfh.st library, and lets an admin pick one of its icons. */
export function LibraryPanel({
  hostName,
  hasIcon,
  onChoose,
}: {
  hostName: string
  hasIcon: boolean
  onChoose: (choice: PendingIcon) => void
}) {
  const { t } = useTranslation()
  const searchId = useId()
  const [query, setQuery] = useState(hostName)
  const library = useIconLibrarySearch(query)
  const trimmed = query.trim()
  // The first result is labelled "Suggested" only for the untouched host-name search on a host with no icon.
  const suggestionMode = !hasIcon && trimmed === hostName.trim()
  const unavailable = isAxiosError(library.error) && library.error.response?.status === LIBRARY_UNAVAILABLE_STATUS

  return (
    <div className="space-y-3 pt-3">
      <label htmlFor={searchId} className="block text-sm font-medium text-gray-300">
        {t('proxyHosts.icon.searchLibrary')}
      </label>
      <input id={searchId} type="search" value={query} onChange={(e) => setQuery(e.target.value)} className={INPUT_CLASS} />

      {unavailable ? (
        <p role="alert" className="text-sm text-amber-300">
          {t('proxyHosts.icon.libraryUnavailable')}
        </p>
      ) : library.isFetching && !library.data ? (
        <p role="status" className="text-sm text-gray-400">
          {t('proxyHosts.icon.searching')}
        </p>
      ) : library.data && library.data.icons.length === 0 ? (
        <p className="text-sm text-gray-400">{t('proxyHosts.icon.noResults')}</p>
      ) : library.data ? (
        <ul className="grid grid-cols-4 gap-2 sm:grid-cols-6">
          {library.data.icons.map((entry, index) => (
            <li key={entry.reference}>
              <button
                type="button"
                aria-label={entry.name}
                onClick={() =>
                  onChoose({
                    kind: 'set',
                    request: { source: 'selfhst', reference: entry.reference },
                    preview: { source: 'selfhst', url: entry.preview_url },
                  })
                }
                className="flex w-full flex-col items-center gap-1 rounded-md border border-gray-700 p-2 hover:bg-gray-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-blue-500"
              >
                <img
                  src={entry.preview_url}
                  alt=""
                  width={40}
                  height={40}
                  loading="lazy"
                  referrerPolicy="no-referrer"
                  className="object-contain"
                />
                <span className="w-full truncate text-center text-xs text-gray-300">{entry.name}</span>
                {suggestionMode && index === 0 && (
                  <span className="rounded bg-blue-500/20 px-1.5 text-[10px] font-semibold uppercase text-blue-200">
                    {t('proxyHosts.icon.suggested')}
                  </span>
                )}
              </button>
            </li>
          ))}
        </ul>
      ) : null}

      {library.data && (
        <p className="text-xs text-gray-400">
          {t('proxyHosts.icon.attributionFrom')}{' '}
          <a href={library.data.attribution.url} target="_blank" rel="noopener noreferrer" className="text-blue-300 underline">
            selfh.st
          </a>
          , {t('proxyHosts.icon.attributionLicense', { license: library.data.attribution.license })}
        </p>
      )}
    </div>
  )
}

/**
 * Reads a file as a `data:` URL for the preview. A data URL is used rather than a `blob:` object URL because the
 * app's Content-Security-Policy allows `img-src data:` but not `blob:`.
 */
function readAsDataUrl(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(reader.error ?? new Error('Failed to read the selected file'))
    reader.readAsDataURL(file)
  })
}

/**
 * Uploads an image after a client-side check of its type and size, or takes an https image link. Both are staged
 * until the host form is saved. The server stores a file, and fetches a link, only then.
 */
export function UploadPanel({ onChoose }: { onChoose: (choice: PendingIcon) => void }) {
  const { t } = useTranslation()
  const inputId = useId()
  const linkInputId = useId()
  const linkErrorId = useId()
  const [error, setError] = useState<string | null>(null)
  const [link, setLink] = useState('')
  const [linkError, setLinkError] = useState<string | null>(null)

  const handleFile = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0]
    if (!file) {
      return
    }
    if (!ACCEPTED_UPLOAD_TYPES.includes(file.type)) {
      setError(t('proxyHosts.icon.uploadType'))
      return
    }
    if (file.size > MAX_UPLOAD_BYTES) {
      setError(t('proxyHosts.icon.uploadTooLarge'))
      return
    }
    setError(null)
    try {
      const previewUrl = await readAsDataUrl(file)
      onChoose({ kind: 'upload', file, previewUrl })
    } catch {
      setError(t('proxyHosts.icon.uploadReadFailed'))
    }
  }

  /** Stages the link. The server fetches it when the host form is saved, so a fetch error appears after Save. */
  const stageLink = () => {
    const url = link.trim()
    if (url === '') {
      setLinkError(t('proxyHosts.icon.linkEmpty'))
      return
    }
    if (!url.toLowerCase().startsWith(HTTPS_PREFIX)) {
      setLinkError(t('proxyHosts.icon.linkNotHttps'))
      return
    }
    setLinkError(null)
    onChoose({ kind: 'set', request: { source: 'link', url }, preview: { source: 'upload', url } })
  }

  return (
    <div className="space-y-5 pt-3">
      <div className="space-y-3">
        <label htmlFor={inputId} className="block text-sm font-medium text-gray-300">
          {t('proxyHosts.icon.uploadLabel')}
        </label>
        <input
          id={inputId}
          type="file"
          accept={ACCEPTED_UPLOAD_TYPES.join(',')}
          onChange={handleFile}
          className="block w-full text-sm text-gray-300 file:mr-3 file:rounded-md file:border-0 file:bg-gray-700 file:px-3 file:py-2 file:text-white"
        />
        {error && (
          <p role="alert" className="text-sm text-red-400">
            {error}
          </p>
        )}
      </div>

      <div className="space-y-3 border-t border-gray-800 pt-4">
        <label htmlFor={linkInputId} className="block text-sm font-medium text-gray-300">
          {t('proxyHosts.icon.linkLabel')}
        </label>
        <div className="flex gap-2">
          <input
            id={linkInputId}
            type="url"
            inputMode="url"
            autoComplete="off"
            placeholder={t('proxyHosts.icon.linkPlaceholder')}
            value={link}
            aria-invalid={linkError !== null}
            aria-describedby={linkError ? linkErrorId : undefined}
            onChange={(e) => setLink(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                stageLink()
              }
            }}
            className={INPUT_CLASS}
          />
          <Button type="button" variant="secondary" onClick={stageLink}>
            {t('proxyHosts.icon.linkUse')}
          </Button>
        </div>
        <p className="text-xs text-gray-500">{t('proxyHosts.icon.linkHint')}</p>
        {linkError && (
          <p id={linkErrorId} role="alert" className="text-sm text-red-400">
            {linkError}
          </p>
        )}
      </div>
    </div>
  )
}

/** Picks a Lucide symbol and two colours. Nothing is saved until the form is saved. */
export function SymbolPanel({
  initial,
  hostName,
  onChoose,
}: {
  initial: Extract<IconView, { source: 'lucide' }> | null
  hostName: string
  onChoose: (choice: PendingIcon) => void
}) {
  const { t } = useTranslation()
  const searchId = useId()
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState<string | null>(initial?.lucide_name ?? null)
  const [fg, setFg] = useState(initial?.fg_color ?? DEFAULT_LUCIDE_FG)
  const [bg, setBg] = useState(initial?.bg_color ?? DEFAULT_LUCIDE_BG)
  const lowContrast = contrastRatio(fg, bg) < LOW_CONTRAST_THRESHOLD

  const chosen: IconView | null = selected ? { source: 'lucide', lucide_name: selected, fg_color: fg, bg_color: bg } : null

  return (
    <div className="space-y-3 pt-3">
      <label htmlFor={searchId} className="block text-sm font-medium text-gray-300">
        {t('proxyHosts.icon.searchSymbols')}
      </label>
      <input id={searchId} type="search" value={query} onChange={(e) => setQuery(e.target.value)} className={INPUT_CLASS} />

      <div className="max-h-56 overflow-y-auto">
        <Suspense fallback={<p className="text-sm text-gray-400">{t('proxyHosts.icon.searching')}</p>}>
          <LucideSymbolGrid query={query} selected={selected} onSelect={setSelected} />
        </Suspense>
      </div>

      <div className="grid gap-3 sm:grid-cols-2">
        <ColourField label={t('proxyHosts.icon.foreground')} value={fg} onChange={setFg} />
        <ColourField label={t('proxyHosts.icon.background')} value={bg} onChange={setBg} />
      </div>

      <div className="flex flex-col items-start gap-3 sm:flex-row sm:items-center">
        <HostIconGlyph icon={chosen} size={PREVIEW_SIZE} name={hostName} fallback={null} />
        <div className="space-y-2">
          {lowContrast && (
            <p role="status" className="text-xs text-amber-300">
              {t('proxyHosts.icon.contrastHint')}
            </p>
          )}
          <Button
            type="button"
            variant="primary"
            disabled={!chosen || !selected}
            onClick={() => {
              if (selected) {
                onChoose({
                  kind: 'set',
                  request: { source: 'lucide', lucide_name: selected, fg_color: fg, bg_color: bg },
                  preview: { source: 'lucide', lucide_name: selected, fg_color: fg, bg_color: bg },
                })
              }
            }}
          >
            {t('proxyHosts.icon.useThisIcon')}
          </Button>
        </div>
      </div>
    </div>
  )
}

/** A colour input with eight preset swatches. Presets are plain buttons, so they are keyboard reachable. */
function ColourField({ label, value, onChange }: { label: string; value: string; onChange: (hex: string) => void }) {
  const inputId = useId()
  return (
    <div className="space-y-2">
      <div className="flex items-center gap-2">
        <label htmlFor={inputId} className="text-sm text-gray-300">
          {label}
        </label>
        <input
          id={inputId}
          type="color"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          className="h-8 w-12 cursor-pointer rounded border border-gray-700 bg-gray-900"
        />
      </div>
      <ul className="flex flex-wrap gap-1.5">
        {SWATCHES.map((hex) => (
          <li key={hex}>
            <button
              type="button"
              aria-label={hex}
              aria-pressed={value === hex}
              onClick={() => onChange(hex)}
              className={`h-6 w-6 rounded-full border ${value === hex ? 'ring-2 ring-blue-500' : 'border-gray-600'} focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-blue-500`}
              style={{ backgroundColor: hex }}
            />
          </li>
        ))}
      </ul>
    </div>
  )
}

/** Picks an emoji by typing or pasting it. Only the first grapheme cluster is kept. */
export function EmojiPanel({
  initial,
  hostName,
  onChoose,
}: {
  initial: string
  hostName: string
  onChoose: (choice: PendingIcon) => void
}) {
  const { t } = useTranslation()
  const inputId = useId()
  const [value, setValue] = useState(initial)
  const valid = isLikelyEmoji(value)
  const chosen: IconView | null = valid ? { source: 'emoji', emoji: value } : null

  return (
    <div className="space-y-3 pt-3">
      <label htmlFor={inputId} className="block text-sm font-medium text-gray-300">
        {t('proxyHosts.icon.emojiLabel')}
      </label>
      <input
        id={inputId}
        type="text"
        inputMode="text"
        autoComplete="off"
        value={value}
        onChange={(e) => setValue(firstGrapheme(e.target.value))}
        className={INPUT_CLASS}
      />
      <p className="text-xs text-gray-500">{t('proxyHosts.icon.emojiHint')}</p>

      <div className="flex flex-col items-start gap-3 sm:flex-row sm:items-center">
        <HostIconGlyph icon={chosen} size={PREVIEW_SIZE} name={hostName} fallback={null} />
        <Button
          type="button"
          variant="primary"
          disabled={!chosen}
          onClick={() => {
            if (chosen) {
              onChoose({ kind: 'set', request: { source: 'emoji', emoji: value }, preview: chosen })
            }
          }}
        >
          {t('proxyHosts.icon.useThisIcon')}
        </Button>
      </div>
    </div>
  )
}
