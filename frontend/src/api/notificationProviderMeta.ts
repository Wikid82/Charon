import type { TFunction } from 'i18next';

/**
 * Single source of truth for notification provider types on the frontend.
 *
 * Lives outside `api/notifications.ts` so UI components can import the helpers
 * without pulling in the HTTP client, and so page tests that mock the API module
 * still get the real metadata.
 */

/** Placeholder shown in the URL input: either a translated key or a fixed literal. */
type UrlPlaceholder = { i18nKey: string } | { literal: string };

interface ProviderTypeMeta {
  /** The form shows a credential field. False for webpush, whose key is server-generated. */
  userEntersToken: boolean;
  jsonTemplates: boolean;
  /** i18n key for the credential label. Used when `userEntersToken` is true. */
  tokenLabelKey?: string;
  /** i18n key for the credential placeholder. Used when `userEntersToken` is true. */
  tokenPlaceholderKey?: string;
  urlPlaceholder: UrlPlaceholder;
}

const GOTIFY_TOKEN_LABEL_KEY = 'notificationProviders.gotifyToken';
const GOTIFY_TOKEN_PLACEHOLDER_KEY = 'notificationProviders.gotifyTokenPlaceholder';
const WEBHOOK_URL_PLACEHOLDER: UrlPlaceholder = { literal: 'https://example.com/webhook' };

export const PROVIDER_TYPE_META = {
  discord: {
    userEntersToken: false,
    jsonTemplates: true,
    urlPlaceholder: { literal: 'https://discord.com/api/webhooks/...' },
  },
  gotify: {
    userEntersToken: true,
    jsonTemplates: true,
    tokenLabelKey: GOTIFY_TOKEN_LABEL_KEY,
    tokenPlaceholderKey: GOTIFY_TOKEN_PLACEHOLDER_KEY,
    urlPlaceholder: { literal: 'https://gotify.example.com/message' },
  },
  webhook: {
    userEntersToken: false,
    jsonTemplates: true,
    urlPlaceholder: WEBHOOK_URL_PLACEHOLDER,
  },
  email: {
    userEntersToken: false,
    jsonTemplates: false,
    urlPlaceholder: { literal: 'user@example.com, admin@example.com' },
  },
  telegram: {
    userEntersToken: true,
    jsonTemplates: true,
    tokenLabelKey: 'notificationProviders.telegramBotToken',
    tokenPlaceholderKey: 'notificationProviders.telegramBotTokenPlaceholder',
    urlPlaceholder: { literal: '987654321' },
  },
  slack: {
    userEntersToken: true,
    jsonTemplates: true,
    tokenLabelKey: 'notificationProviders.slackWebhookUrl',
    tokenPlaceholderKey: 'notificationProviders.slackWebhookUrlPlaceholder',
    urlPlaceholder: { literal: '#general' },
  },
  pushover: {
    userEntersToken: true,
    jsonTemplates: true,
    tokenLabelKey: 'notificationProviders.pushoverApiToken',
    tokenPlaceholderKey: 'notificationProviders.pushoverApiTokenPlaceholder',
    urlPlaceholder: { i18nKey: 'notificationProviders.pushoverUserKeyPlaceholder' },
  },
  ntfy: {
    userEntersToken: true,
    jsonTemplates: true,
    tokenLabelKey: 'notificationProviders.ntfyAccessToken',
    tokenPlaceholderKey: 'notificationProviders.ntfyAccessTokenPlaceholder',
    urlPlaceholder: { literal: 'https://ntfy.sh/my-topic' },
  },
  pinglet: {
    userEntersToken: true,
    jsonTemplates: true,
    tokenLabelKey: 'notificationProviders.pingletApiKey',
    tokenPlaceholderKey: 'notificationProviders.pingletApiKeyPlaceholder',
    // The generic URL field is hidden for Pinglet: the server derives the display URL.
    urlPlaceholder: { literal: '' },
  },
  webpush: {
    userEntersToken: false,
    jsonTemplates: true,
    urlPlaceholder: WEBHOOK_URL_PLACEHOLDER,
  },
} as const satisfies Record<string, ProviderTypeMeta>;

export type SupportedNotificationProviderType = keyof typeof PROVIDER_TYPE_META;

export const SUPPORTED_NOTIFICATION_PROVIDER_TYPES: readonly SupportedNotificationProviderType[] =
  Object.keys(PROVIDER_TYPE_META) as SupportedNotificationProviderType[];

/** Type guard for a lower-case provider type. Callers normalise case first. */
export const isSupportedNotificationProviderType = (type: string | undefined): type is SupportedNotificationProviderType =>
  typeof type === 'string' && (SUPPORTED_NOTIFICATION_PROVIDER_TYPES as readonly string[]).includes(type);

/** Metadata for a provider type, matched case-insensitively. Undefined for unknown types. */
const metaFor = (type: string | undefined): ProviderTypeMeta | undefined => {
  const normalized = type?.toLowerCase();
  return isSupportedNotificationProviderType(normalized) ? PROVIDER_TYPE_META[normalized] : undefined;
};

/** True when the form shows a credential field for this type. */
export const providerUserEntersToken = (type: string | undefined): boolean =>
  metaFor(type)?.userEntersToken ?? false;

/** True when the type can use a JSON payload template. */
export const providerSupportsJSONTemplates = (type: string | undefined): boolean =>
  metaFor(type)?.jsonTemplates ?? false;

/** i18n key for the credential label. Unknown types fall back to the Gotify label. */
export const providerTokenLabelKey = (type: string | undefined): string =>
  metaFor(type)?.tokenLabelKey ?? GOTIFY_TOKEN_LABEL_KEY;

/** i18n key for the credential placeholder. Unknown types fall back to the Gotify placeholder. */
export const providerTokenPlaceholderKey = (type: string | undefined): string =>
  metaFor(type)?.tokenPlaceholderKey ?? GOTIFY_TOKEN_PLACEHOLDER_KEY;

/** Translated or literal URL placeholder. Unknown types fall back to the generic webhook example. */
export const providerUrlPlaceholder = (t: TFunction, type: string | undefined): string => {
  const placeholder = (metaFor(type) ?? PROVIDER_TYPE_META.webhook).urlPlaceholder;
  return 'i18nKey' in placeholder ? t(placeholder.i18nKey) : placeholder.literal;
};
