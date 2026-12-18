import { useWatch, type Control, type FieldErrors, type UseFormRegister } from 'react-hook-form';
import { useTranslation } from 'react-i18next';

import { providerTokenLabelKey, providerTokenPlaceholderKey } from '../../api/notificationProviderMeta';
import {
  isValidPingletApiKey,
  isValidPingletNamespace,
  isValidPingletTopic,
  pingletEffectiveHost,
} from './pingletSettings';

import type { NotificationProvider } from '../../api/notifications';
import type { FC } from 'react';

type ProviderFormValues = Partial<NotificationProvider>;

const inputClassName =
  'mt-1 block w-full rounded-md border-gray-300 shadow-sm focus:border-blue-500 focus:ring-blue-500 dark:bg-gray-700 dark:border-gray-600 dark:text-white sm:text-sm';
const errorTextClassName = 'text-red-500 text-xs';
const helpTextClassName = 'text-xs text-gray-500 mt-1';

/** Validator for the custom server URL. Returns true when valid, or the message to show. */
export type ValidateBaseUrl = (value: string | undefined) => true | string;

interface PingletProviderFieldsProps {
  register: UseFormRegister<ProviderFormValues>;
  control: Control<ProviderFormValues>;
  errors: FieldErrors<ProviderFormValues>;
  /** The provider being edited. Undefined when creating. */
  initialData?: Partial<NotificationProvider>;
  validateBaseUrl: ValidateBaseUrl;
}

/**
 * Pinglet-specific fields of the provider form: namespace, topic, API key and the closed Advanced
 * section (priority, level and custom server URL). The API key uses the shared token input id and
 * test id, so the write-only key flow matches the other token providers.
 */
export const PingletProviderFields: FC<PingletProviderFieldsProps> = ({
  register,
  control,
  errors,
  initialData,
  validateBaseUrl,
}) => {
  const { t } = useTranslation();
  const baseUrl = useWatch({ control, name: 'pinglet.base_url' });
  const apiKey = useWatch({ control, name: 'gotify_token' });

  const storedHost = pingletEffectiveHost(initialData?.pinglet?.base_url);
  const currentHost = pingletEffectiveHost(baseUrl);
  // The backend keeps a stored key only while the destination host is unchanged (see §3.3 of the Pinglet spec).
  const hostChanged = Boolean(initialData?.has_token) && storedHost !== null && currentHost !== null && storedHost !== currentHost;
  const keyRequired = !initialData?.has_token || hostChanged;
  const showStoredKey = Boolean(initialData?.has_token) && !hostChanged;
  const trimmedKey = apiKey?.trim() ?? '';
  const showFormatHint = trimmedKey.length > 0 && !trimmedKey.startsWith('pinglet_');

  const namespaceError = errors.pinglet?.namespace?.message as string | undefined;
  const topicError = errors.pinglet?.topic?.message as string | undefined;
  const apiKeyError = errors.gotify_token?.message as string | undefined;
  const baseUrlError = errors.pinglet?.base_url?.message as string | undefined;

  const namespaceHelpId = 'provider-pinglet-namespace-help';
  const topicHelpId = 'provider-pinglet-topic-help';
  const apiKeyHelpId = 'provider-gotify-token-help';
  const baseUrlHelpId = 'provider-pinglet-base-url-help';

  return (
    <div className="space-y-4" data-testid="provider-pinglet-fields">
      <div>
        <label htmlFor="provider-pinglet-namespace" className="block text-sm font-medium text-gray-700 dark:text-gray-300">
          {t('notificationProviders.pingletNamespace')} <span aria-hidden="true">*</span>
        </label>
        <input
          id="provider-pinglet-namespace"
          type="text"
          autoComplete="off"
          {...register('pinglet.namespace', {
            required: t('errors.required') as string,
            validate: (value) => isValidPingletNamespace((value ?? '').trim()) || (t('notificationProviders.pingletNamespaceInvalid') as string),
          })}
          data-testid="provider-pinglet-namespace"
          className={inputClassName}
          aria-invalid={namespaceError ? 'true' : 'false'}
          aria-describedby={namespaceError ? `${namespaceHelpId} provider-pinglet-namespace-error` : namespaceHelpId}
        />
        <p id={namespaceHelpId} className={helpTextClassName}>{t('notificationProviders.pingletNamespaceHelp')}</p>
        {namespaceError && (
          <span id="provider-pinglet-namespace-error" data-testid="provider-pinglet-namespace-error" className={errorTextClassName}>
            {namespaceError}
          </span>
        )}
      </div>

      <div>
        <label htmlFor="provider-pinglet-topic" className="block text-sm font-medium text-gray-700 dark:text-gray-300">
          {t('notificationProviders.pingletTopic')} <span aria-hidden="true">*</span>
        </label>
        <input
          id="provider-pinglet-topic"
          type="text"
          autoComplete="off"
          {...register('pinglet.topic', {
            required: t('errors.required') as string,
            validate: (value) => isValidPingletTopic((value ?? '').trim()) || (t('notificationProviders.pingletTopicInvalid') as string),
          })}
          data-testid="provider-pinglet-topic"
          className={inputClassName}
          aria-invalid={topicError ? 'true' : 'false'}
          aria-describedby={topicError ? `${topicHelpId} provider-pinglet-topic-error` : topicHelpId}
        />
        <p id={topicHelpId} className={helpTextClassName}>{t('notificationProviders.pingletTopicHelp')}</p>
        {topicError && (
          <span id="provider-pinglet-topic-error" data-testid="provider-pinglet-topic-error" className={errorTextClassName}>
            {topicError}
          </span>
        )}
      </div>

      <div>
        <label htmlFor="provider-gotify-token" className="block text-sm font-medium text-gray-700 dark:text-gray-300">
          {t(providerTokenLabelKey('pinglet'))} <span aria-hidden="true">*</span>
        </label>
        <input
          id="provider-gotify-token"
          type="password"
          autoComplete="new-password"
          {...register('gotify_token', {
            validate: (value) => {
              const key = (value ?? '').trim();
              if (key.length === 0) {
                if (!keyRequired) return true;
                return (hostChanged
                  ? t('notificationProviders.pingletApiKeyReenterError')
                  : t('errors.required')) as string;
              }
              return isValidPingletApiKey(key) || (t('notificationProviders.pingletApiKeyInvalid') as string);
            },
          })}
          data-testid="provider-gotify-token"
          placeholder={showStoredKey
            ? t('notificationProviders.gotifyTokenKeepPlaceholder')
            : t(providerTokenPlaceholderKey('pinglet'))}
          className={inputClassName}
          aria-invalid={apiKeyError ? 'true' : 'false'}
          aria-describedby={[apiKeyHelpId, apiKeyError ? 'provider-gotify-token-error' : null, showStoredKey ? 'gotify-token-stored-hint' : null].filter(Boolean).join(' ')}
        />
        {showStoredKey && (
          <p id="gotify-token-stored-hint" data-testid="gotify-token-stored-indicator" className="text-xs text-green-600 dark:text-green-400 mt-1">
            {t('notificationProviders.gotifyTokenStored')}
          </p>
        )}
        {hostChanged && (
          <p className="text-xs text-amber-600 dark:text-amber-400 mt-1" data-testid="provider-pinglet-reenter-hint">
            {t('notificationProviders.pingletApiKeyReenterHint')}
          </p>
        )}
        {showFormatHint && (
          <p className="text-xs text-amber-600 dark:text-amber-400 mt-1" data-testid="provider-pinglet-key-format-hint">
            {t('notificationProviders.pingletApiKeyFormatHint')}
          </p>
        )}
        <p id={apiKeyHelpId} className={helpTextClassName}>{t('notificationProviders.gotifyTokenWriteOnlyHint')}</p>
        {apiKeyError && (
          <span id="provider-gotify-token-error" data-testid="provider-gotify-token-error" className={errorTextClassName}>
            {apiKeyError}
          </span>
        )}
      </div>

      <details className="rounded-md border border-gray-200 dark:border-gray-700 p-3" data-testid="provider-pinglet-advanced">
        <summary className="cursor-pointer text-sm font-medium text-gray-700 dark:text-gray-300">
          {t('notificationProviders.pingletAdvanced')}
        </summary>
        <div className="mt-3 space-y-4">
          <div>
            <label htmlFor="provider-pinglet-priority" className="block text-sm font-medium text-gray-700 dark:text-gray-300">
              {t('notificationProviders.pingletPriority')}
            </label>
            <select id="provider-pinglet-priority" {...register('pinglet.priority')} data-testid="provider-pinglet-priority" className={inputClassName}>
              <option value="">{t('notificationProviders.pingletDefaultOption')}</option>
              <option value="silent">{t('notificationProviders.pingletPrioritySilent')}</option>
              <option value="normal">{t('notificationProviders.pingletPriorityNormal')}</option>
              <option value="urgent">{t('notificationProviders.pingletPriorityUrgent')}</option>
            </select>
          </div>

          <div>
            <label htmlFor="provider-pinglet-level" className="block text-sm font-medium text-gray-700 dark:text-gray-300">
              {t('notificationProviders.pingletLevel')}
            </label>
            <select id="provider-pinglet-level" {...register('pinglet.level')} data-testid="provider-pinglet-level" className={inputClassName}>
              <option value="">{t('notificationProviders.pingletDefaultOption')}</option>
              <option value="info">{t('notificationProviders.pingletLevelInfo')}</option>
              <option value="success">{t('notificationProviders.pingletLevelSuccess')}</option>
              <option value="warning">{t('notificationProviders.pingletLevelWarning')}</option>
              <option value="error">{t('notificationProviders.pingletLevelError')}</option>
            </select>
          </div>

          <div>
            <label htmlFor="provider-pinglet-base-url" className="block text-sm font-medium text-gray-700 dark:text-gray-300">
              {t('notificationProviders.pingletBaseUrl')}
            </label>
            <input
              id="provider-pinglet-base-url"
              type="text"
              inputMode="url"
              autoComplete="off"
              {...register('pinglet.base_url', { validate: validateBaseUrl })}
              data-testid="provider-pinglet-base-url"
              className={inputClassName}
              aria-invalid={baseUrlError ? 'true' : 'false'}
              aria-describedby={baseUrlError ? `${baseUrlHelpId} provider-pinglet-base-url-error` : baseUrlHelpId}
            />
            <p id={baseUrlHelpId} className={helpTextClassName}>{t('notificationProviders.pingletBaseUrlHelp')}</p>
            {baseUrlError && (
              <span id="provider-pinglet-base-url-error" data-testid="provider-pinglet-base-url-error" className={errorTextClassName}>
                {baseUrlError}
              </span>
            )}
          </div>
        </div>
      </details>
    </div>
  );
};
