import client from './client';
import {
  isSupportedNotificationProviderType,
  providerUserEntersToken,
  type SupportedNotificationProviderType,
} from './notificationProviderMeta';

export { SUPPORTED_NOTIFICATION_PROVIDER_TYPES, type SupportedNotificationProviderType } from './notificationProviderMeta';

const DEFAULT_PROVIDER_TYPE: SupportedNotificationProviderType = 'discord';

const resolveProviderTypeOrThrow = (type: string | undefined): SupportedNotificationProviderType => {
  if (typeof type === 'undefined') {
    return DEFAULT_PROVIDER_TYPE;
  }

  const normalizedType = type.toLowerCase();
  if (isSupportedNotificationProviderType(normalizedType)) {
    return normalizedType;
  }

  throw new Error(`Unsupported notification provider type: ${type}`);
};

export type PingletPriority = '' | 'silent' | 'normal' | 'urgent';
export type PingletLevel = '' | 'info' | 'success' | 'warning' | 'error';

/** Typed Pinglet settings. The API key is not part of this object; it travels in `token`. */
export interface PingletSettings {
  namespace: string;
  topic: string;
  /** Empty means the default pinglet.dev server. */
  base_url: string;
  priority: PingletPriority;
  level: PingletLevel;
}

/** Notification provider configuration. */
export interface NotificationProvider {
  id: string;
  name: string;
  type: string;
  /** Omitted for standard users; `has_url` tells them whether a URL is set. Derived by the server for Pinglet. */
  url?: string;
  has_url?: boolean;
  config?: string;
  service_config?: string;
  legacy_url?: string;
  template?: string;
  gotify_token?: string;
  token?: string;
  has_token?: boolean;
  /** Pinglet settings. Omitted for other types and for non-admin reads. */
  pinglet?: PingletSettings;
  enabled: boolean;
  notify_proxy_hosts: boolean;
  notify_remote_servers: boolean;
  notify_domains: boolean;
  notify_certs: boolean;
  notify_uptime: boolean;
  notify_security_waf_blocks: boolean;
  notify_security_acl_denies: boolean;
  notify_security_rate_limit_hits: boolean;
  notify_security_crowdsec_decisions: boolean;
  managed_legacy_security?: boolean;
  created_at: string;
}

const sanitizeProviderForWriteAction = (data: Partial<NotificationProvider>): Partial<NotificationProvider> => {
  const type = resolveProviderTypeOrThrow(data.type);
  const payload: Partial<NotificationProvider> = {
    ...data,
    type,
  };

  const normalizedToken = typeof payload.gotify_token === 'string' && payload.gotify_token.trim().length > 0
    ? payload.gotify_token.trim()
    : typeof payload.token === 'string' && payload.token.trim().length > 0
      ? payload.token.trim()
      : undefined;

  delete payload.gotify_token;

  // The server takes Pinglet settings only from the typed object and derives the display URL itself.
  if (type === 'pinglet') {
    delete payload.url;
  } else {
    delete payload.pinglet;
  }

  if (!providerUserEntersToken(type)) {
    delete payload.token;
    return payload;
  }

  if (normalizedToken) {
    payload.token = normalizedToken;
  } else {
    delete payload.token;
  }

  return payload;
};

const sanitizeProviderForReadLikeAction = (data: Partial<NotificationProvider>): Partial<NotificationProvider> => {
  const payload = sanitizeProviderForWriteAction(data);
  delete payload.token;
  return payload;
};

/**
 * Fetches all notification providers.
 * @returns Promise resolving to array of NotificationProvider objects
 * @throws {AxiosError} If the request fails
 */
export const getProviders = async () => {
  const response = await client.get<NotificationProvider[]>('/notifications/providers');
  return response.data;
};

/**
 * Creates a new notification provider.
 * @param data - Partial NotificationProvider configuration
 * @returns Promise resolving to the created NotificationProvider
 * @throws {AxiosError} If creation fails
 */
export const createProvider = async (data: Partial<NotificationProvider>) => {
  const response = await client.post<NotificationProvider>('/notifications/providers', sanitizeProviderForWriteAction(data));
  return response.data;
};

/**
 * Updates an existing notification provider.
 * @param id - The provider ID to update
 * @param data - Partial NotificationProvider with fields to update
 * @returns Promise resolving to the updated NotificationProvider
 * @throws {AxiosError} If update fails or provider not found
 */
export const updateProvider = async (id: string, data: Partial<NotificationProvider>) => {
  const response = await client.put<NotificationProvider>(`/notifications/providers/${id}`, sanitizeProviderForWriteAction(data));
  return response.data;
};

/**
 * Deletes a notification provider.
 * @param id - The provider ID to delete
 * @throws {AxiosError} If deletion fails or provider not found
 */
export const deleteProvider = async (id: string) => {
  await client.delete(`/notifications/providers/${id}`);
};

/**
 * Tests a notification provider by sending a test message.
 * @param provider - Provider configuration to test
 * @throws {AxiosError} If test fails
 */
export const testProvider = async (provider: Partial<NotificationProvider>) => {
  await client.post('/notifications/providers/test', sanitizeProviderForReadLikeAction(provider));
};

/**
 * Fetches all available notification templates.
 * @returns Promise resolving to array of NotificationTemplate objects
 * @throws {AxiosError} If the request fails
 */
export const getTemplates = async () => {
  const response = await client.get<NotificationTemplate[]>('/notifications/templates');
  return response.data;
};

/** Notification template definition. */
export interface NotificationTemplate {
  id: string;
  name: string;
}

/**
 * Previews a notification with sample data.
 * @param provider - Provider configuration for preview
 * @param data - Optional sample data for template rendering
 * @returns Promise resolving to preview result
 * @throws {AxiosError} If preview fails
 */
export const previewProvider = async (provider: Partial<NotificationProvider>, data?: Record<string, unknown>) => {
  const payload: Record<string, unknown> = sanitizeProviderForReadLikeAction(provider) as Record<string, unknown>;
  if (data) payload.data = data;
  const response = await client.post('/notifications/providers/preview', payload);
  return response.data;
};

// External (saved) templates API
/** External notification template configuration. */
export interface ExternalTemplate {
  id: string;
  name: string;
  description?: string;
  config?: string;
  template?: string;
  created_at?: string;
}

/**
 * Fetches all external notification templates.
 * @returns Promise resolving to array of ExternalTemplate objects
 * @throws {AxiosError} If the request fails
 */
export const getExternalTemplates = async () => {
  const response = await client.get<ExternalTemplate[]>('/notifications/external-templates');
  return response.data;
};

/**
 * Creates a new external notification template.
 * @param data - Partial ExternalTemplate configuration
 * @returns Promise resolving to the created ExternalTemplate
 * @throws {AxiosError} If creation fails
 */
export const createExternalTemplate = async (data: Partial<ExternalTemplate>) => {
  const response = await client.post<ExternalTemplate>('/notifications/external-templates', data);
  return response.data;
};

/**
 * Updates an existing external notification template.
 * @param id - The template ID to update
 * @param data - Partial ExternalTemplate with fields to update
 * @returns Promise resolving to the updated ExternalTemplate
 * @throws {AxiosError} If update fails or template not found
 */
export const updateExternalTemplate = async (id: string, data: Partial<ExternalTemplate>) => {
  const response = await client.put<ExternalTemplate>(`/notifications/external-templates/${id}`, data);
  return response.data;
};

/**
 * Deletes an external notification template.
 * @param id - The template ID to delete
 * @throws {AxiosError} If deletion fails or template not found
 */
export const deleteExternalTemplate = async (id: string) => {
  await client.delete(`/notifications/external-templates/${id}`);
};

/**
 * Previews an external template with sample data.
 * @param templateId - Optional existing template ID to preview
 * @param template - Optional template content string
 * @param data - Optional sample data for rendering
 * @returns Promise resolving to preview result
 * @throws {AxiosError} If preview fails
 */
export const previewExternalTemplate = async (templateId?: string, template?: string, data?: Record<string, unknown>) => {
  const payload: Record<string, unknown> = {};
  if (templateId) payload.template_id = templateId;
  if (template) payload.template = template;
  if (data) payload.data = data;
  const response = await client.post('/notifications/external-templates/preview', payload);
  return response.data;
};

// Web Push provider
/** A single browser/device subscription registered for Web Push delivery. */
export interface WebPushSubscription {
  id: string;
  endpoint: string;
  user_agent?: string;
  created_at: string;
  last_seen_at: string;
}

/** Payload shape for registering a new Web Push subscription, matching the browser's `PushSubscription.toJSON()` output. */
export interface WebPushSubscriptionPayload {
  endpoint: string;
  keys: {
    p256dh: string;
    auth: string;
  };
  user_agent?: string;
}

/**
 * Provisions the (singleton) Web Push notification provider. Admin-only —
 * the backend route rejects non-admin callers with a 403.
 * @param data - Provider name and the RFC 8292 VAPID subject (a `mailto:` or `https:` URI)
 * @returns Promise resolving to the created NotificationProvider
 * @throws {AxiosError} 409 if already provisioned, 400 for an invalid vapid_subject
 */
export const provisionWebPush = async (data: { name: string; vapid_subject: string }) => {
  const response = await client.post<NotificationProvider>('/notifications/providers/webpush/provision', data);
  return response.data;
};

/**
 * Fetches the public VAPID key needed to create a browser push subscription.
 * @returns Promise resolving to the base64url-encoded VAPID public key
 * @throws {AxiosError} 404 if Web Push has not been provisioned yet
 */
export const getWebPushVapidPublicKey = async () => {
  const response = await client.get<{ vapid_public_key: string }>('/notifications/providers/webpush/vapid-public-key');
  return response.data;
};

/**
 * Registers (or idempotently re-registers) this device's push subscription.
 * @param subscription - The subscription details from `PushSubscription.toJSON()` plus the device's user agent
 * @returns Promise resolving to the subscription's id and endpoint
 * @throws {AxiosError} 404 if not provisioned, 503 if the provider is disabled, 400 for a malformed payload
 */
export const subscribeWebPush = async (subscription: WebPushSubscriptionPayload) => {
  const response = await client.post<{ id: string; endpoint: string }>('/notifications/providers/webpush/subscriptions', subscription);
  return response.data;
};

/**
 * Fetches the caller's own Web Push subscriptions.
 * @returns Promise resolving to an array of WebPushSubscription objects
 * @throws {AxiosError} If the request fails
 */
export const listWebPushSubscriptions = async () => {
  const response = await client.get<WebPushSubscription[]>('/notifications/providers/webpush/subscriptions');
  return response.data;
};

/**
 * Deletes a Web Push subscription owned by the caller.
 * @param id - The subscription ID to delete
 * @throws {AxiosError} 404 if not found or not owned by the caller
 */
export const unsubscribeWebPush = async (id: string) => {
  await client.delete(`/notifications/providers/webpush/subscriptions/${id}`);
};
