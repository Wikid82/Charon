import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useHostIcon } from '../hooks/useHostIcon'
import HostIconGlyph from './HostIconGlyph'
import { EmojiPanel, LibraryPanel, SymbolPanel, UploadPanel } from './HostIconPickerPanels'
import { Button } from './ui/Button'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from './ui/Dialog'
import { Tabs, TabsContent, TabsList, TabsTrigger } from './ui/Tabs'

import type { IconView, SetIconRequest } from '../api/hostIconTypes'

/** A choice made in the picker. Nothing is saved until the host form is saved. */
export type PendingIcon =
  /** selfh.st, Lucide or emoji: one PUT. `preview` is what the form shows before saving. */
  | { kind: 'set'; request: SetIconRequest; preview: IconView }
  /** An image chosen in the Upload tab. The object URL is revoked when the choice changes or the picker unmounts. */
  | { kind: 'upload'; file: File; previewUrl: string }
  /** Remove the host's current icon. */
  | { kind: 'remove' }

export interface HostIconPickerProps {
  /** Proxy host UUID. Undefined for a host that has not been saved yet, so there is no saved icon to show. */
  hostUuid?: string
  /** Host name: the first letter is the fallback, and the library search starts from it. */
  hostName: string
  pending: PendingIcon | null
  onPendingChange: (pending: PendingIcon | null) => void
}

/** Size of the icon on the form row. */
const ROW_ICON_SIZE = 40
/** Picker tabs in display order. Ids also key the translation strings under proxyHosts.icon.tabs. */
const TAB_IDS = ['library', 'upload', 'symbol', 'emoji'] as const

/**
 * Shows the host's icon (saved, or the pending choice) with Change and Remove actions. Change opens a dialog with
 * four tabs: selfh.st library, upload, Lucide symbol and emoji.
 */
export default function HostIconPicker({ hostUuid, hostName, pending, onPendingChange }: HostIconPickerProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const saved = useHostIcon(hostUuid)
  const savedIcon: IconView | null = saved.data?.icon ?? null
  const hasIcon = pending ? pending.kind !== 'remove' : savedIcon !== null

  // Free the preview object URL when the upload choice is replaced, cleared or the picker unmounts.
  useEffect(() => {
    if (pending?.kind !== 'upload') {
      return
    }
    const previewUrl = pending.previewUrl
    return () => URL.revokeObjectURL(previewUrl)
  }, [pending])

  const choose = (choice: PendingIcon) => {
    onPendingChange(choice)
    setOpen(false)
  }

  return (
    <div className="space-y-2">
      <span className="block text-sm font-medium text-gray-300">{t('proxyHosts.icon.label')}</span>
      <div className="flex items-center gap-3">
        <PreviewRow pending={pending} savedIcon={savedIcon} hostName={hostName} />
        <Button type="button" variant="secondary" onClick={() => setOpen(true)}>
          {t('proxyHosts.icon.change')}
        </Button>
      </div>
      <p className="text-xs text-gray-500">{t('proxyHosts.icon.help')}</p>

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-w-xl bg-gray-900 text-white">
          <DialogHeader>
            <DialogTitle>{t('proxyHosts.icon.dialogTitle')}</DialogTitle>
          </DialogHeader>
          <div className="px-6 pb-6">
            <Tabs defaultValue="library">
              <TabsList className="flex w-full flex-wrap">
                {TAB_IDS.map((id) => (
                  <TabsTrigger key={id} value={id}>
                    {t(`proxyHosts.icon.tabs.${id}`)}
                  </TabsTrigger>
                ))}
              </TabsList>
              <TabsContent value="library">
                <LibraryPanel hostName={hostName} hasIcon={hasIcon} onChoose={choose} />
              </TabsContent>
              <TabsContent value="upload">
                <UploadPanel onChoose={choose} />
              </TabsContent>
              <TabsContent value="symbol">
                <SymbolPanel initial={savedIcon?.source === 'lucide' ? savedIcon : null} hostName={hostName} onChoose={choose} />
              </TabsContent>
              <TabsContent value="emoji">
                <EmojiPanel initial={savedIcon?.source === 'emoji' ? savedIcon.emoji : ''} hostName={hostName} onChoose={choose} />
              </TabsContent>
            </Tabs>
            {hasIcon && (
              <div className="mt-6 flex justify-end border-t border-gray-800 pt-4">
                <Button type="button" variant="secondary" onClick={() => choose({ kind: 'remove' })}>
                  {t('proxyHosts.icon.remove')}
                </Button>
              </div>
            )}
          </div>
        </DialogContent>
      </Dialog>
    </div>
  )
}

/** Preview on the form row. A selfh.st choice is shown from its CDN preview, which is only ever loaded here. */
function PreviewRow({
  pending,
  savedIcon,
  hostName,
}: {
  pending: PendingIcon | null
  savedIcon: IconView | null
  hostName: string
}) {
  const size = ROW_ICON_SIZE
  if (pending?.kind === 'upload') {
    return (
      <img
        src={pending.previewUrl}
        alt=""
        width={size}
        height={size}
        data-testid="host-icon-preview-image"
        className="shrink-0 rounded-lg object-contain"
      />
    )
  }
  if (pending?.kind === 'set' && pending.preview.source === 'selfhst') {
    return (
      <img
        src={pending.preview.url}
        alt=""
        width={size}
        height={size}
        referrerPolicy="no-referrer"
        loading="lazy"
        data-testid="host-icon-preview-image"
        className="shrink-0 rounded-lg object-contain"
      />
    )
  }
  if (pending?.kind === 'set') {
    return <HostIconGlyph icon={pending.preview} size={size} name={hostName} />
  }
  if (pending?.kind === 'remove') {
    return <HostIconGlyph icon={null} size={size} name={hostName} />
  }
  return <HostIconGlyph icon={savedIcon} size={size} name={hostName} />
}
