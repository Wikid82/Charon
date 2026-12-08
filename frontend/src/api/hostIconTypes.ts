/**
 * Proxy host icon wire types. They mirror the backend's `services.IconView` and the icon management responses
 * in `backend/internal/api/handlers/host_icon_handler.go`.
 */

/**
 * Client view of a host's icon, shared by the launcher, the picker and the uptime card. Image sources carry a
 * same-origin `url`; the Lucide source is drawn from the bundle and the emoji source is plain text.
 */
export type IconView =
  | { source: 'selfhst' | 'upload'; url: string; source_ref?: string }
  | { source: 'lucide'; lucide_name: string; fg_color: string; bg_color: string }
  | { source: 'emoji'; emoji: string }

/**
 * Body of `PUT /proxy-hosts/:uuid/icon`. Each source accepts only its own fields. A `link` is fetched once by the
 * server and stored as an upload, so the response is an upload icon.
 */
export type SetIconRequest =
  | { source: 'selfhst'; reference: string }
  | { source: 'link'; url: string }
  | { source: 'lucide'; lucide_name: string; fg_color: string; bg_color: string }
  | { source: 'emoji'; emoji: string }

/** Response of `GET`/`PUT`/`POST /proxy-hosts/:uuid/icon`. `host_uuid` is the proxy host's UUID. */
export interface HostIconResponse {
  host_uuid: string
  icon: IconView
  updated_at: string
}

/** Response of `POST /host-icons/link-preview`: Charon's normalized PNG of the link, as a data: URL. */
export interface IconLinkPreviewResponse {
  data_url: string
}

/** One selfh.st library result. `preview_url` points at jsDelivr and is only ever loaded by the admin picker. */
export interface IconLibraryEntry {
  reference: string
  name: string
  preview_url: string
}

/** Licence notice that must accompany library results (CC BY 4.0). */
export interface IconLibraryAttribution {
  text: string
  license: string
  url: string
}

/** Response of `GET /host-icons/library`. */
export interface IconLibraryResult {
  icons: IconLibraryEntry[]
  attribution: IconLibraryAttribution
}
