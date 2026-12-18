import type { PingletSettings } from '../../api/notifications';

/**
 * Client-side mirror of the Pinglet rules enforced by the backend (`notify_pinglet.go`) and by
 * Hermes `providers/pinglet` v0.5.0. The server stays authoritative; these checks give inline errors
 * before a save.
 */

/** Host used when the custom server URL is blank. */
export const PINGLET_DEFAULT_HOST = 'pinglet.dev';

const NAMESPACE_MAX_LENGTH = 128;
const API_KEY_MAX_LENGTH = 256;
const NAMESPACE_PATTERN = /^[A-Za-z0-9._~-]+$/;
const TOPIC_MAX_LENGTH = 32;
const TOPIC_CHARACTERS = /^[a-z0-9][a-z0-9_-]*$/;
const TOPIC_END = /[a-z0-9]$/;

/** Blank form state for a new Pinglet provider. */
export const EMPTY_PINGLET_SETTINGS: PingletSettings = {
  namespace: '',
  topic: '',
  base_url: '',
  priority: '',
  level: '',
};

/** True when a trimmed namespace is 1 to 128 unreserved characters and is not `.` or `..`. */
export const isValidPingletNamespace = (value: string): boolean =>
  value.length > 0 &&
  value.length <= NAMESPACE_MAX_LENGTH &&
  value !== '.' &&
  value !== '..' &&
  NAMESPACE_PATTERN.test(value);

/** True when a trimmed topic matches the Hermes v0.5.0 topic rule (1 to 32 characters). */
export const isValidPingletTopic = (value: string): boolean =>
  value.length <= TOPIC_MAX_LENGTH && TOPIC_CHARACTERS.test(value) && TOPIC_END.test(value);

/**
 * True when a custom server URL is blank (default server) or an https URL. The backend allows plain http
 * only when the operator opts in for development (CHARON_NOTIFY_ALLOW_HTTP with CHARON_ENV set). The
 * browser cannot read that flag, so it requires https; the server stays authoritative.
 */
export const isValidPingletBaseUrl = (value: string | undefined): boolean => {
  const trimmed = value?.trim() ?? '';
  if (trimmed === '') return true;
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'https:' && parsed.host !== '';
  } catch {
    return false;
  }
};

/** True when a trimmed API key is at most 256 characters and has no whitespace or control characters. */
export const isValidPingletApiKey = (value: string): boolean =>
  [...value].length <= API_KEY_MAX_LENGTH && !/[\s\p{Cc}]/u.test(value);

/**
 * The lower-cased host (with port) a custom server URL sends to, or the default host when the URL is
 * blank. Returns null when the URL cannot be parsed, so callers can skip the host comparison.
 */
export const pingletEffectiveHost = (baseUrl: string | undefined): string | null => {
  const trimmed = baseUrl?.trim() ?? '';
  if (trimmed === '') return PINGLET_DEFAULT_HOST;
  try {
    return new URL(trimmed).host.toLowerCase();
  } catch {
    return null;
  }
};

/**
 * Template presets for Pinglet. They use `toJSON` so message text is escaped, and they carry the
 * lower-case `priority` and `level` values Pinglet accepts.
 */
export const PINGLET_TEMPLATE_PRESETS = {
  minimal: '{"message": {{toJSON .Message}}, "title": {{toJSON .Title}}}',
  detailed:
    '{"title": {{toJSON .Title}}, "message": {{toJSON .Message}}, "data": {"host": {{toJSON .HostName}}, "host_ip": {{toJSON .HostIP}}, "service_count": {{toJSON .ServiceCount}}}}',
} as const;
