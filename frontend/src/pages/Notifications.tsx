import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { isAxiosError } from 'axios';
import { Bell, BellRing, Plus, Trash2, Edit2, Send, Check, X, Loader2 } from 'lucide-react';
import { useEffect, useState, type FC, type FormEvent } from 'react';
import { useForm, useWatch } from 'react-hook-form';
import { useTranslation } from 'react-i18next';

import {
  isSupportedNotificationProviderType,
  providerSupportsJSONTemplates,
  providerTokenLabelKey,
  providerTokenPlaceholderKey,
  providerUrlPlaceholder,
  providerUserEntersToken,
  type SupportedNotificationProviderType,
} from '../api/notificationProviderMeta';
import { getProviders, createProvider, updateProvider, deleteProvider, testProvider, getTemplates, previewProvider, type NotificationProvider, getExternalTemplates, previewExternalTemplate, type ExternalTemplate, createExternalTemplate, updateExternalTemplate, deleteExternalTemplate, type NotificationTemplate, provisionWebPush, getWebPushVapidPublicKey, subscribeWebPush, listWebPushSubscriptions, unsubscribeWebPush, type WebPushSubscription } from '../api/notifications';
import { PingletProviderFields } from '../components/notifications/PingletProviderFields';
import { EMPTY_PINGLET_SETTINGS, PINGLET_TEMPLATE_PRESETS } from '../components/notifications/pingletSettings';
import { Button } from '../components/ui/Button';
import { Card } from '../components/ui/Card';
import { useAuth } from '../hooks/useAuth';
import { toast } from '../utils/toast';
import { urlBase64ToUint8Array } from '../utils/webpush';

const DISCORD_PROVIDER_TYPE: SupportedNotificationProviderType = 'discord';

const isUnsupportedProviderType = (providerType: string | undefined): boolean => !isSupportedNotificationProviderType(providerType?.toLowerCase());

const normalizeProviderType = (providerType: string | undefined): SupportedNotificationProviderType => {
  const normalized = providerType?.toLowerCase();
  return isSupportedNotificationProviderType(normalized) ? normalized : DISCORD_PROVIDER_TYPE;
};

const normalizeProviderPayloadForSubmit = (data: Partial<NotificationProvider>): Partial<NotificationProvider> => {
  const type = normalizeProviderType(data.type);
  const payload: Partial<NotificationProvider> = {
    ...data,
    type,
  };

  if (providerUserEntersToken(type)) {
    const normalizedToken = typeof payload.gotify_token === 'string' ? payload.gotify_token.trim() : '';

    if (normalizedToken.length > 0) {
      payload.token = normalizedToken;
    } else {
      delete payload.token;
    }
  } else {
    delete payload.token;
  }

  delete payload.gotify_token;
  return payload;
};

/** Built-in JSON payload templates for the generic providers. Pinglet has its own presets. */
const GENERIC_TEMPLATE_PRESETS = {
  minimal: '{"message": "{{.Message}}", "title": "{{.Title}}", "time": "{{.Time}}", "event": "{{.EventType}}"}',
  detailed: `{"title": "{{.Title}}", "message": "{{.Message}}", "time": "{{.Time}}", "event": "{{.EventType}}", "host": "{{.HostName}}", "host_ip": "{{.HostIP}}", "service_count": {{.ServiceCount}}, "services": {{.Services}}}`,
} as const;

const defaultProviderValues: Partial<NotificationProvider> = {
  type: DISCORD_PROVIDER_TYPE,
  enabled: true,
  config: '',
  gotify_token: '',
  pinglet: EMPTY_PINGLET_SETTINGS,
  template: 'minimal',
  notify_proxy_hosts: true,
  notify_remote_servers: true,
  notify_domains: true,
  notify_certs: true,
  notify_uptime: true,
  notify_security_waf_blocks: false,
  notify_security_acl_denies: false,
  notify_security_rate_limit_hits: false,
  notify_security_crowdsec_decisions: false,
};

const ProviderForm: FC<{
  initialData?: Partial<NotificationProvider>;
  isAdmin: boolean;
  onClose: () => void;
  onSubmit: (data: Partial<NotificationProvider>) => void;
}> = ({ initialData, isAdmin, onClose, onSubmit }) => {
  const { t } = useTranslation();
  const { register, handleSubmit, control, getValues, setValue, reset, formState: { errors } } = useForm({
    defaultValues: defaultProviderValues,
  });

  const [testStatus, setTestStatus] = useState<'idle' | 'success' | 'error'>('idle');
  const [previewContent, setPreviewContent] = useState<string | null>(null);
  const [previewError, setPreviewError] = useState<string | null>(null);

  // Clear transient test/preview output when the edited provider changes. Done during
  // render (guarded by the tracked previous value) rather than in an effect.
  const [syncedInitialData, setSyncedInitialData] = useState(initialData);
  if (syncedInitialData !== initialData) {
    setSyncedInitialData(initialData);
    setTestStatus('idle');
    setPreviewContent(null);
    setPreviewError(null);
  }

  useEffect(() => {
    // Reset form state per open/edit to avoid event checkbox leakage between runs.
    const normalizedInitialData = initialData
      ? {
        ...defaultProviderValues,
        ...initialData,
        type: normalizeProviderType(initialData.type),
        gotify_token: '',
        pinglet: { ...EMPTY_PINGLET_SETTINGS, ...initialData.pinglet },
      }
      : defaultProviderValues;

    reset(normalizedInitialData);
  }, [initialData, reset]);

  const testMutation = useMutation({
    mutationFn: testProvider,
    onSuccess: () => {
      setTestStatus('success');
      setTimeout(() => setTestStatus('idle'), 3000);
    },
    onError: (err: Error) => {
      setTestStatus('error');
      toast.error(err.message || t('notificationProviders.testFailed'));
      setTimeout(() => setTestStatus('idle'), 3000);
    }
  });

  const handleTest = () => {
    const formData = getValues();
    const currentType = normalizeProviderType(formData.type);
    if (!formData.id && currentType !== 'email') {
      toast.error(t('notificationProviders.saveBeforeTesting'));
      return;
    }
    testMutation.mutate({ ...formData, type: currentType } as Partial<NotificationProvider>);
  };

  const handlePreview = async () => {
    const formData = getValues();
    setPreviewContent(null);
    setPreviewError(null);
    try {
      // If using an external saved template (id), call previewExternalTemplate with template_id
      if (formData.template && typeof formData.template === 'string' && formData.template.length === 36) {
        const res = await previewExternalTemplate(formData.template);
        setPreviewContent(res.parsed ? JSON.stringify(res.parsed, null, 2) : res.rendered);
      } else {
        const res = await previewProvider({ ...formData, type: normalizeProviderType(formData.type) } as Partial<NotificationProvider>);
        setPreviewContent(res.parsed ? JSON.stringify(res.parsed, null, 2) : res.rendered);
      }
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setPreviewError(msg || 'Failed to generate preview');
    }
  };

  const watchedType = useWatch({ control, name: 'type' });
  const watchedId = useWatch({ control, name: 'id' });
  const template = useWatch({ control, name: 'template' });
  const type = normalizeProviderType(watchedType);
  const isTelegram = type === 'telegram';
  const isEmail = type === 'email';
  const isSlack = type === 'slack';
  const isPushover = type === 'pushover';
  const isNtfy = type === 'ntfy';
  const isWebPush = type === 'webpush';
  const isPinglet = type === 'pinglet';
  const templatePresets = isPinglet ? PINGLET_TEMPLATE_PRESETS : GENERIC_TEMPLATE_PRESETS;
  const isNew = !watchedId;
  const showsTokenField = providerUserEntersToken(type);
  useEffect(() => {
    if (!providerUserEntersToken(type)) {
      setValue('gotify_token', '', { shouldDirty: false, shouldTouch: false });
    }
  }, [type, setValue]);

  const { data: builtins } = useQuery({ queryKey: ['notificationTemplates'], queryFn: getTemplates });
  const { data: externalTemplates } = useQuery({ queryKey: ['externalTemplates'], queryFn: getExternalTemplates });

  const setTemplate = (templateStr: string, templateName?: string) => {
    // If templateName is provided, set template selection as well
    if (templateName) setValue('template', templateName);
    setValue('config', templateStr);
  };

  // Client-side URL validation keeps the form open and prevents navigation on invalid input.
  const validateUrl = (value: string | undefined) => {
    if (!value) return true;
    try {
      const parsed = new URL(value);
      return parsed.protocol !== 'http:' && parsed.protocol !== 'https:' ? t('notificationProviders.invalidUrl') : true;
    } catch {
      return t('notificationProviders.invalidUrl');
    }
  };

  return (
    <form onSubmit={handleSubmit((data) => onSubmit(normalizeProviderPayloadForSubmit(data as Partial<NotificationProvider>)))} className="space-y-4" data-testid="provider-form">
      <div>
        <label htmlFor="provider-name" className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('notificationProviders.providerName')} <span aria-hidden="true">*</span></label>
        <input
          id="provider-name"
          {...register('name', { required: t('errors.required') as string })}
          data-testid="provider-name"
          className="mt-1 block w-full rounded-md border-gray-300 shadow-sm focus:border-blue-500 focus:ring-blue-500 dark:bg-gray-700 dark:border-gray-600 dark:text-white sm:text-sm"
          aria-invalid={errors.name ? 'true' : 'false'}
        />
        {errors.name && <span className="text-red-500 text-xs">{errors.name.message as string}</span>}
      </div>

      <div>
        <label htmlFor="provider-type" className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('common.type')}</label>
        <select
          id="provider-type"
          {...register('type')}
          data-testid="provider-type"
          disabled={isWebPush}
          className="mt-1 block w-full rounded-md border-gray-300 shadow-sm focus:border-blue-500 focus:ring-blue-500 dark:bg-gray-700 dark:border-gray-600 dark:text-white sm:text-sm"
        >
          <option value="discord">Discord</option>
          <option value="gotify">Gotify</option>
          <option value="webhook">{t('notificationProviders.genericWebhook')}</option>
          <option value="email">Email</option>
          <option value="telegram">{t('notificationProviders.telegram')}</option>
          <option value="slack">{t('notificationProviders.slack')}</option>
          <option value="pushover">Pushover</option>
          <option value="ntfy">{t('notificationProviders.ntfy')}</option>
          <option value="pinglet">{t('notificationProviders.pinglet')}</option>
          {/* Web Push provisioning is a dedicated singleton flow (see the Web
              Push panel below); this option only ever appears when editing
              an already-provisioned row, never as a choice for a new one. */}
          {isWebPush && <option value="webpush">Web Push</option>}
        </select>
      </div>

      {!isWebPush && !isPinglet && (
        <div>
          <label htmlFor="provider-url" className="block text-sm font-medium text-gray-700 dark:text-gray-300">
            {isEmail
              ? t('notificationProviders.recipients')
              : isTelegram
                ? t('notificationProviders.telegramChatId')
                : isSlack
                  ? t('notificationProviders.slackChannelName')
                  : isPushover
                    ? t('notificationProviders.pushoverUserKey')
                    : isNtfy
                      ? <>{t('notificationProviders.ntfyTopicUrl')} <span aria-hidden="true">*</span></>
                      : <>{t('notificationProviders.urlWebhook')} <span aria-hidden="true">*</span></>}
          </label>
          {isEmail && (
            <p id="email-recipients-help" className="text-xs text-gray-500 mt-0.5">
              {t('notificationProviders.recipientsHelp')}
            </p>
          )}
          <input
            id="provider-url"
            {...register('url', {
              required: (isEmail || isSlack) ? false : (t('notificationProviders.urlRequired') as string),
              validate: (isEmail || isTelegram || isSlack || isPushover) ? undefined : validateUrl,
            })}
            data-testid="provider-url"
            placeholder={providerUrlPlaceholder(t, type)}
            className={`mt-1 block w-full rounded-md border-gray-300 shadow-sm focus:border-blue-500 focus:ring-blue-500 dark:bg-gray-700 dark:border-gray-600 dark:text-white sm:text-sm ${errors.url ? 'border-red-500' : ''}`}
            aria-invalid={errors.url ? 'true' : 'false'}
            aria-describedby={isEmail ? 'email-recipients-help' : errors.url ? 'provider-url-error' : undefined}
          />
          {!isEmail && errors.url && (
            <span id="provider-url-error" data-testid="provider-url-error" className="text-red-500 text-xs">
              {errors.url.message as string}
            </span>
          )}
        </div>
      )}

      {isWebPush && (
        <p className="text-xs text-gray-500" data-testid="webpush-provider-form-note">
          Web Push devices are managed from the Web Push panel above — subscribe or unsubscribe a device there. The settings below control which events this provider dispatches.
        </p>
      )}

      {isEmail && (
        <div role="note" className="rounded-md bg-blue-50 dark:bg-blue-900/20 border border-blue-200 dark:border-blue-800 p-3">
          <p className="text-sm text-blue-800 dark:text-blue-200">
            {t('notificationProviders.emailSmtpNotice')}
          </p>
        </div>
      )}

      {isPinglet && (
        <PingletProviderFields
          register={register}
          control={control}
          errors={errors}
          initialData={initialData}
          validateBaseUrl={validateUrl}
        />
      )}

      {showsTokenField && !isPinglet && (
        <div>
          <label htmlFor="provider-gotify-token" className="block text-sm font-medium text-gray-700 dark:text-gray-300">
            {t(providerTokenLabelKey(type))}
          </label>
          <input
            id="provider-gotify-token"
            type="password"
            autoComplete="new-password"
            {...register('gotify_token')}
            data-testid="provider-gotify-token"
            placeholder={initialData?.has_token ? t('notificationProviders.gotifyTokenKeepPlaceholder') : t(providerTokenPlaceholderKey(type))}
            className="mt-1 block w-full rounded-md border-gray-300 shadow-sm focus:border-blue-500 focus:ring-blue-500 dark:bg-gray-700 dark:border-gray-600 dark:text-white sm:text-sm"
            aria-describedby={initialData?.has_token ? 'gotify-token-stored-hint' : undefined}
          />
          {initialData?.has_token && (
            <p id="gotify-token-stored-hint" data-testid="gotify-token-stored-indicator" className="text-xs text-green-600 dark:text-green-400 mt-1">
              {t('notificationProviders.gotifyTokenStored')}
            </p>
          )}
          <p className="text-xs text-gray-500 mt-1">{t('notificationProviders.gotifyTokenWriteOnlyHint')}</p>
        </div>
      )}

      {providerSupportsJSONTemplates(type) && (
        <div>
          <label className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('notificationProviders.jsonPayloadTemplate')}</label>
          <div className="flex gap-2 mb-2 mt-1">
            <Button type="button" size="sm" variant={template === 'minimal' ? 'primary' : 'secondary'} onClick={() => setTemplate(templatePresets.minimal, 'minimal')}>
              {t('notificationProviders.minimalTemplate')}
            </Button>
            <Button type="button" size="sm" variant={template === 'detailed' ? 'primary' : 'secondary'} onClick={() => setTemplate(templatePresets.detailed, 'detailed')}>
              {t('notificationProviders.detailedTemplate')}
            </Button>
            <Button type="button" size="sm" variant={template === 'custom' ? 'primary' : 'secondary'} onClick={() => setValue('template', 'custom')}>
              {t('notificationProviders.customTemplate')}
            </Button>
          </div>
          <div className="mt-2">
            <label className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('notificationProviders.template')}</label>
            <select {...register('template')} className="mt-1 block w-full rounded-md border-gray-300 shadow-sm focus:border-blue-500 focus:ring-blue-500 dark:bg-gray-700 dark:border-gray-600 dark:text-white sm:text-sm">
              {/* Built-in template options */}
              {builtins?.map((t: NotificationTemplate) => (
                <option key={t.id} value={t.id}>{t.name}</option>
              ))}
              {/* External saved templates (id values are UUIDs) */}
              {externalTemplates?.map((t: ExternalTemplate) => (
                <option key={t.id} value={t.id}>{t.name}</option>
              ))}
            </select>
          </div>
          <textarea
            {...register('config')}
            data-testid="provider-config"
            rows={8}
            className="mt-1 block w-full font-mono text-xs rounded-md border-gray-300 shadow-sm focus:border-blue-500 focus:ring-blue-500 dark:bg-gray-700 dark:border-gray-600 dark:text-white"
            placeholder='{"text": "{{.Message}}"}'
          />
          <p className="text-xs text-gray-500 mt-1">
            {t('notificationProviders.availableVariables')}
          </p>
          {isPinglet && (
            <p className="text-xs text-gray-500 mt-1" data-testid="provider-pinglet-template-help">
              {t('notificationProviders.pingletTemplateHelp')}
            </p>
          )}
          {isPinglet && template === 'detailed' && (
            <p className="text-xs text-amber-600 dark:text-amber-400 mt-1" data-testid="provider-pinglet-detailed-warning">
              {t('notificationProviders.pingletDetailedProWarning')}
            </p>
          )}
        </div>
      )}

      <div className="space-y-2 border-t border-gray-200 dark:border-gray-700 pt-4">
        <h4 className="text-sm font-medium text-gray-900 dark:text-white">{t('notificationProviders.notificationEvents')}</h4>
        <div className="grid grid-cols-2 gap-2">
          <div className="flex items-center">
            <input type="checkbox" {...register('notify_proxy_hosts')} data-testid="notify-proxy-hosts" className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded" />
            <label className="ml-2 block text-sm text-gray-700 dark:text-gray-300">{t('notificationProviders.proxyHosts')}</label>
          </div>
          <div className="flex items-center">
            <input type="checkbox" {...register('notify_remote_servers')} data-testid="notify-remote-servers" className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded" />
            <label className="ml-2 block text-sm text-gray-700 dark:text-gray-300">{t('notificationProviders.remoteServers')}</label>
          </div>
          <div className="flex items-center">
            <input type="checkbox" {...register('notify_domains')} data-testid="notify-domains" className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded" />
            <label className="ml-2 block text-sm text-gray-700 dark:text-gray-300">{t('notificationProviders.domainsNotify')}</label>
          </div>
          <div className="flex items-center">
            <input type="checkbox" {...register('notify_certs')} data-testid="notify-certs" className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded" />
            <label className="ml-2 block text-sm text-gray-700 dark:text-gray-300">{t('notificationProviders.certificates')}</label>
          </div>
          <div className="flex items-center">
            <input type="checkbox" {...register('notify_uptime')} data-testid="notify-uptime" className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded" />
            <label className="ml-2 block text-sm text-gray-700 dark:text-gray-300">{t('notificationProviders.uptime')}</label>
          </div>
        </div>

        <div className="pt-2">
          <h5 className="text-sm font-medium text-gray-900 dark:text-white">{t('notificationProviders.securityEventSubscriptions')}</h5>
          <p className="text-xs text-gray-500 mt-0.5">{t('notificationProviders.securityEventSubscriptionsHelp')}</p>
        </div>
        <div className="grid grid-cols-1 gap-2">
          <div className="flex items-center">
            <input type="checkbox" {...register('notify_security_waf_blocks')} data-testid="notify-security-waf-blocks" className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded" />
            <label className="ml-2 block text-sm text-gray-700 dark:text-gray-300">{t('notificationProviders.wafBlocks')}</label>
          </div>
          <div className="flex items-center">
            <input type="checkbox" {...register('notify_security_acl_denies')} data-testid="notify-security-acl-denies" className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded" />
            <label className="ml-2 block text-sm text-gray-700 dark:text-gray-300">{t('notificationProviders.aclDenials')}</label>
          </div>
          <div className="flex items-center">
            <input type="checkbox" {...register('notify_security_rate_limit_hits')} data-testid="notify-security-rate-limit-hits" className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded" />
            <label className="ml-2 block text-sm text-gray-700 dark:text-gray-300">{t('notificationProviders.rateLimitHits')}</label>
          </div>
          <div className="flex items-center">
            <input id="notify-security-crowdsec-decisions" type="checkbox" {...register('notify_security_crowdsec_decisions')} data-testid="notify-security-crowdsec-decisions" className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded" />
            <label htmlFor="notify-security-crowdsec-decisions" className="ml-2 block text-sm text-gray-700 dark:text-gray-300">{t('notificationProviders.crowdsecDecisions')}</label>
          </div>
        </div>
      </div>

      <div className="flex items-center">
        <input
          type="checkbox"
          {...register('enabled')}
          data-testid="provider-enabled"
          className="h-4 w-4 text-blue-600 focus:ring-blue-500 border-gray-300 rounded"
        />
        <label className="ml-2 block text-sm text-gray-900 dark:text-gray-300">{t('common.enabled')}</label>
      </div>

      <div className="flex justify-end gap-2 pt-4">
        <Button variant="secondary" onClick={onClose}>{t('common.cancel')}</Button>
        {isAdmin && (
          <Button
            type="button"
            variant="secondary"
            onClick={handlePreview}
            disabled={testMutation.isPending}
            data-testid="provider-preview-btn"
            className="min-w-20"
          >
            {t('notificationProviders.preview')}
          </Button>
        )}
        {isAdmin && (
          <Button
            type="button"
            variant="secondary"
            onClick={handleTest}
            disabled={testMutation.isPending || (isNew && !isEmail)}
            data-testid="provider-test-btn"
            className="min-w-20"
          >
            {testMutation.isPending ? <Loader2 className="w-4 h-4 animate-spin mx-auto" /> :
             testStatus === 'success' ? <Check className="w-4 h-4 text-green-500 mx-auto" /> :
             testStatus === 'error' ? <X className="w-4 h-4 text-red-500 mx-auto" /> :
             t('common.test')}
          </Button>
        )}
        <Button type="submit" data-testid="provider-save-btn">{t('common.save')}</Button>
      </div>
      {previewError && <div className="mt-2 text-sm text-red-600">{t('notificationProviders.previewError')}: {previewError}</div>}
      {previewContent && (
        <div className="mt-2">
          <label className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('notificationProviders.previewResult')}</label>
          <pre className="mt-1 p-2 bg-gray-50 dark:bg-gray-800 rounded text-xs overflow-auto whitespace-pre-wrap">{previewContent}</pre>
        </div>
      )}
    </form>
  );
};

const TemplateForm: FC<{
  initialData?: Partial<ExternalTemplate>;
  onClose: () => void;
  onSubmit: (data: Partial<ExternalTemplate>) => void;
  }> = ({ initialData, onClose, onSubmit }) => {
    const { t } = useTranslation();
    const { register, handleSubmit, getValues } = useForm({
    defaultValues: initialData || { template: 'custom', config: '' }
  });

  const [preview, setPreview] = useState<string | null>(null);
  const [previewErr, setPreviewErr] = useState<string | null>(null);

  const handlePreview = async () => {
    setPreview(null);
    setPreviewErr(null);
    const form = getValues();
    try {
      const res = await previewExternalTemplate(undefined, form.config, { Title: 'Preview Title', Message: 'Preview Message', Time: new Date().toISOString(), EventType: 'preview' });
      setPreview(res.parsed ? JSON.stringify(res.parsed, null, 2) : res.rendered);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err);
      setPreviewErr(msg || 'Preview failed');
    }
  };

  return (
    <form onSubmit={handleSubmit(onSubmit)} className="space-y-3">
      <div>
        <label htmlFor="template-name" className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('common.name')}</label>
        <input id="template-name" data-testid="template-name" {...register('name', { required: true })} className="mt-1 block w-full rounded-md" />
      </div>
      <div>
        <label htmlFor="template-description" className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('common.description')}</label>
        <input id="template-description" data-testid="template-description" {...register('description')} className="mt-1 block w-full rounded-md" />
      </div>
      <div>
        <label htmlFor="template-type" className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('notificationProviders.templateType')}</label>
        <select id="template-type" data-testid="template-type" {...register('template')} className="mt-1 block w-full rounded-md">
          <option value="minimal">{t('notificationProviders.minimal')}</option>
          <option value="detailed">{t('notificationProviders.detailed')}</option>
          <option value="custom">{t('notificationProviders.custom')}</option>
        </select>
      </div>
      <div>
        <label htmlFor="template-config" className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('notificationProviders.configJson')}</label>
        <textarea id="template-config" data-testid="template-config" {...register('config')} rows={6} className="mt-1 block w-full font-mono text-xs rounded-md" />
      </div>
      <div className="flex justify-end gap-2">
        <Button variant="secondary" onClick={onClose} data-testid="template-cancel-btn">{t('common.cancel')}</Button>
        <Button type="button" variant="secondary" onClick={handlePreview} data-testid="template-preview-btn">{t('notificationProviders.preview')}</Button>
        <Button type="submit" data-testid="template-save-btn">{t('common.save')}</Button>
      </div>
      {previewErr && <div className="text-sm text-red-600">{previewErr}</div>}
      {preview && (
        <div>
          <label className="block text-sm font-medium text-gray-700 dark:text-gray-300">{t('notificationProviders.preview')}</label>
          <pre className="mt-1 p-2 bg-gray-50 dark:bg-gray-800 rounded text-xs overflow-auto whitespace-pre-wrap">{preview}</pre>
        </div>
      )}
    </form>
  );
};

// supportsWebPushBrowserApi returns true if this browser can register a
// service worker and subscribe to push notifications at all.
const supportsWebPushBrowserApi = (): boolean =>
  typeof navigator !== 'undefined' && 'serviceWorker' in navigator && typeof window !== 'undefined' && 'PushManager' in window;

const WEBPUSH_SW_PATH = '/sw.js';

const WebPushCard: FC<{ isAdmin: boolean }> = ({ isAdmin }) => {
  const queryClient = useQueryClient();
  const [provisionName, setProvisionName] = useState('Web Push');
  const [vapidSubject, setVapidSubject] = useState('');
  const [subscribeError, setSubscribeError] = useState<string | null>(null);

  const browserSupported = supportsWebPushBrowserApi();

  const vapidQuery = useQuery({
    queryKey: ['webpushVapidPublicKey'],
    queryFn: getWebPushVapidPublicKey,
    enabled: browserSupported,
    retry: false,
  });

  const isProvisioned = Boolean(vapidQuery.data?.vapid_public_key);
  const notProvisioned = vapidQuery.isError && isAxiosError(vapidQuery.error) && vapidQuery.error.response?.status === 404;

  const subscriptionsQuery = useQuery({
    queryKey: ['webpushSubscriptions'],
    queryFn: listWebPushSubscriptions,
    enabled: browserSupported && isProvisioned,
  });

  const provisionMutation = useMutation({
    mutationFn: provisionWebPush,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['webpushVapidPublicKey'] });
      queryClient.invalidateQueries({ queryKey: ['notificationProviders'] });
      toast.success('Web Push provisioned.');
      setVapidSubject('');
    },
    onError: (err: Error) => toast.error(err.message || 'Failed to provision Web Push.'),
  });

  const subscribeMutation = useMutation({
    mutationFn: subscribeWebPush,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['webpushSubscriptions'] });
      toast.success('This device is now subscribed to push notifications.');
    },
  });

  const unsubscribeMutation = useMutation({
    mutationFn: unsubscribeWebPush,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['webpushSubscriptions'] }),
    onError: (err: Error) => toast.error(err.message || 'Failed to remove subscription.'),
  });

  const handleProvision = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    provisionMutation.mutate({ name: provisionName.trim() || 'Web Push', vapid_subject: vapidSubject.trim() });
  };

  const handleSubscribe = async () => {
    setSubscribeError(null);
    if (!vapidQuery.data?.vapid_public_key) return;

    try {
      const permission = await Notification.requestPermission();
      if (permission !== 'granted') {
        // Permission denial isn't a Charon-side error: show an inline
        // message only, make no backend call, create no provider-side row.
        setSubscribeError('Notification permission was not granted for this browser.');
        return;
      }

      const registration = await navigator.serviceWorker.register(WEBPUSH_SW_PATH);
      const subscription = await registration.pushManager.subscribe({
        userVisibleOnly: true,
        // Cast needed because TS's DOM lib types PushSubscriptionOptionsInit's
        // applicationServerKey as BufferSource<ArrayBuffer>, which a generic
        // Uint8Array<ArrayBufferLike> doesn't structurally satisfy — the
        // runtime value is a plain Uint8Array, which the Push API accepts.
        applicationServerKey: urlBase64ToUint8Array(vapidQuery.data.vapid_public_key) as BufferSource,
      });
      const json = subscription.toJSON();

      await subscribeMutation.mutateAsync({
        endpoint: json.endpoint ?? '',
        keys: { p256dh: json.keys?.p256dh ?? '', auth: json.keys?.auth ?? '' },
        user_agent: navigator.userAgent,
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to subscribe this device.';
      setSubscribeError(msg);
      toast.error(msg);
    }
  };

  const handleUnsubscribe = async (subscription: WebPushSubscription) => {
    try {
      if (browserSupported) {
        const registration = await navigator.serviceWorker.getRegistration(WEBPUSH_SW_PATH);
        const activeSubscription = await registration?.pushManager.getSubscription();
        // Only the device whose active subscription matches this row's
        // endpoint can be unsubscribed browser-side; rows for other devices
        // are removed backend-only below.
        if (activeSubscription && activeSubscription.endpoint === subscription.endpoint) {
          await activeSubscription.unsubscribe();
        }
      }
    } catch {
      // Browser-side cleanup is best-effort; the backend row is still removed.
    } finally {
      unsubscribeMutation.mutate(subscription.id);
    }
  };

  return (
    <Card className="p-6" data-testid="webpush-card">
      <h2 className="text-xl font-semibold text-gray-900 dark:text-white flex items-center gap-2 mb-3">
        <BellRing className="w-5 h-5" />
        Web Push
      </h2>

      {!browserSupported && (
        <p className="text-sm text-amber-600 dark:text-amber-400" data-testid="webpush-unsupported">
          This browser does not support Web Push notifications.
        </p>
      )}

      {browserSupported && vapidQuery.isLoading && (
        <p className="text-sm text-gray-500" data-testid="webpush-loading">Loading…</p>
      )}

      {browserSupported && notProvisioned && (
        isAdmin ? (
          <form onSubmit={handleProvision} className="space-y-3" data-testid="webpush-provision-form">
            <p className="text-sm text-gray-500">Web Push has not been set up yet. Provision it once to enable browser push notifications.</p>
            <div>
              <label htmlFor="webpush-provision-name" className="block text-sm font-medium text-gray-700 dark:text-gray-300">Name</label>
              <input
                id="webpush-provision-name"
                data-testid="webpush-provision-name"
                value={provisionName}
                onChange={(event) => setProvisionName(event.target.value)}
                className="mt-1 block w-full rounded-md border-gray-300 shadow-sm focus:border-blue-500 focus:ring-blue-500 dark:bg-gray-700 dark:border-gray-600 dark:text-white sm:text-sm"
              />
            </div>
            <div>
              <label htmlFor="webpush-vapid-subject" className="block text-sm font-medium text-gray-700 dark:text-gray-300">Contact URI (mailto: or https:)</label>
              <input
                id="webpush-vapid-subject"
                data-testid="webpush-vapid-subject"
                required
                value={vapidSubject}
                onChange={(event) => setVapidSubject(event.target.value)}
                placeholder="mailto:admin@example.com"
                className="mt-1 block w-full rounded-md border-gray-300 shadow-sm focus:border-blue-500 focus:ring-blue-500 dark:bg-gray-700 dark:border-gray-600 dark:text-white sm:text-sm"
              />
            </div>
            <Button type="submit" data-testid="webpush-provision-btn" isLoading={provisionMutation.isPending}>
              Provision Web Push
            </Button>
          </form>
        ) : (
          <p className="text-sm text-gray-500" data-testid="webpush-not-provisioned-message">
            Web Push has not been set up yet. Ask an administrator to provision it.
          </p>
        )
      )}

      {browserSupported && isProvisioned && (
        <div className="space-y-4">
          <div>
            <Button onClick={handleSubscribe} data-testid="webpush-subscribe-btn" isLoading={subscribeMutation.isPending}>
              Enable push notifications on this device
            </Button>
            {subscribeError && (
              <p className="text-sm text-red-600 mt-2" data-testid="webpush-subscribe-error">{subscribeError}</p>
            )}
          </div>

          <div>
            <h3 className="text-sm font-medium text-gray-900 dark:text-white mb-2">Subscribed devices</h3>
            <div className="grid gap-2" data-testid="webpush-subscriptions-list">
              {subscriptionsQuery.data?.map((subscription) => (
                <div
                  key={subscription.id}
                  className="flex items-center justify-between p-2 rounded border border-gray-200 dark:border-gray-700"
                  data-testid={`webpush-subscription-row-${subscription.id}`}
                >
                  <span className="text-sm text-gray-700 dark:text-gray-300 truncate max-w-xs">
                    {subscription.user_agent || subscription.endpoint}
                  </span>
                  <Button
                    size="sm"
                    variant="danger"
                    onClick={() => handleUnsubscribe(subscription)}
                    aria-label="Remove this device"
                    data-testid={`webpush-unsubscribe-${subscription.id}`}
                  >
                    <Trash2 className="w-4 h-4" />
                  </Button>
                </div>
              ))}
              {subscriptionsQuery.data?.length === 0 && (
                <p className="text-sm text-gray-500" data-testid="webpush-no-subscriptions">No devices subscribed yet.</p>
              )}
            </div>
          </div>
        </div>
      )}
    </Card>
  );
};

const Notifications: FC = () => {
  const { t } = useTranslation();
  const { user } = useAuth();
  const isAdmin = user?.role === 'admin';
  const queryClient = useQueryClient();
  const [isAdding, setIsAdding] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [managingTemplates, setManagingTemplates] = useState(false);
  const [editingTemplateId, setEditingTemplateId] = useState<string | null>(null);
  const [updateIndicatorId, setUpdateIndicatorId] = useState<string | null>(null);

  const { data: providers, isLoading } = useQuery({
    queryKey: ['notificationProviders'],
    queryFn: getProviders,
  });

  const { data: externalTemplates, isLoading: externalTemplatesLoading } = useQuery({ queryKey: ['externalTemplates'], queryFn: getExternalTemplates });

  const createMutation = useMutation({
    mutationFn: createProvider,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['notificationProviders'] });
      setIsAdding(false);
    },
    // The API client copies the server's error message onto the error, so field-level validation text reaches the user here.
    onError: (err: Error) => toast.error(err.message),
  });

  const updateMutation = useMutation({
    mutationFn: ({ id, data }: { id: string; data: Partial<NotificationProvider> }) => updateProvider(id, data),
    onSuccess: (_data, variables) => {
      queryClient.invalidateQueries({ queryKey: ['notificationProviders'] });
      setEditingId(null);
      // Keep a deterministic update indicator for UI feedback and E2E stability.
      setUpdateIndicatorId(variables.id);
      toast.success(t('common.saved'));
    },
    onError: (err: Error) => toast.error(err.message),
  });

  useEffect(() => {
    if (!updateIndicatorId) return;
    const timer = window.setTimeout(() => setUpdateIndicatorId(null), 3000);
    return () => window.clearTimeout(timer);
  }, [updateIndicatorId]);

  const deleteMutation = useMutation({
    mutationFn: deleteProvider,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['notificationProviders'] });
    },
  });

  const createTemplateMutation = useMutation({
    mutationFn: (data: Partial<ExternalTemplate>) => createExternalTemplate(data),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['externalTemplates'] }),
  });

  const updateTemplateMutation = useMutation({
    mutationFn: ({ id, data }: { id: string; data: Partial<ExternalTemplate> }) => updateExternalTemplate(id, data),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['externalTemplates'] }),
  });

  const deleteTemplateMutation = useMutation({
    mutationFn: (id: string) => deleteExternalTemplate(id),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['externalTemplates'] }),
  });

  const testMutation = useMutation({
    mutationFn: testProvider,
    onSuccess: () => alert(t('notificationProviders.testSent')),
    onError: (err: Error) => alert(`${t('notificationProviders.testFailed')}: ${err.message}`),
  });

  if (isLoading) return <div>{t('common.loading')}</div>;

  return (
    <div className="space-y-6">
      <div className="flex justify-between items-center">
        <h1 className="text-2xl font-bold text-gray-900 dark:text-white flex items-center gap-2">
          <Bell className="w-6 h-6" />
          {t('notificationProviders.title')}
        </h1>
        {isAdmin && (
          <Button onClick={() => setIsAdding(true)} data-testid="add-provider-btn">
            <Plus className="w-4 h-4 mr-2" />
            {t('notificationProviders.addProvider')}
          </Button>
        )}
      </div>

      <WebPushCard isAdmin={isAdmin} />

      {/* External Templates Management */}
      <div className="flex justify-between items-center">
        <h2 className="text-xl font-semibold text-gray-900 dark:text-white">{t('notificationProviders.externalTemplates')}</h2>
        <div className="flex items-center gap-2">
          {isAdmin && (
            <Button onClick={() => setManagingTemplates(!managingTemplates)} variant="secondary" size="sm">
              {managingTemplates ? t('notificationProviders.hideTemplates') : t('notificationProviders.manageTemplates')}
            </Button>
          )}
          {isAdmin && (
            <Button onClick={() => { setEditingTemplateId(null); setManagingTemplates(true); }}>
              <Plus className="w-4 h-4 mr-2" />{t('notificationProviders.newTemplate')}
            </Button>
          )}
        </div>
      </div>

      {/* Standard users always see the template list; create, edit and delete are administrator-only. */}
      {(managingTemplates || !isAdmin) && (
        <div className="space-y-4">
          {/* Template Form area */}
          {editingTemplateId !== null && (
            <Card className="p-4">
              <TemplateForm
                initialData={externalTemplates?.find((t: ExternalTemplate) => t.id === editingTemplateId) as Partial<ExternalTemplate>}
                onClose={() => setEditingTemplateId(null)}
                onSubmit={(data) => {
                  if (editingTemplateId) updateTemplateMutation.mutate({ id: editingTemplateId, data });
                  else createTemplateMutation.mutate(data as Partial<ExternalTemplate>);
                }}
              />
            </Card>
          )}

          {/* Create new when editingTemplateId is null and Manage Templates open -> show form */}
          {isAdmin && editingTemplateId === null && (
            <Card className="p-4">
              <h3 className="font-medium mb-2">{t('notificationProviders.createTemplate')}</h3>
              <TemplateForm
                onClose={() => setManagingTemplates(false)}
                onSubmit={(data) => createTemplateMutation.mutate(data as Partial<ExternalTemplate>)}
              />
            </Card>
          )}

          {/* List of templates */}
          <div className="grid gap-3" data-testid="external-templates-list">
            {externalTemplatesLoading && (
              <div className="text-sm text-gray-500" data-testid="external-templates-loading">
                {t('common.loading')}
              </div>
            )}
            {externalTemplates?.map((t_template: ExternalTemplate) => (
              <Card
                key={t_template.id}
                className="p-4 flex justify-between items-start"
                data-testid={`external-template-row-${t_template.id}`}
              >
                <div>
                  <h4 className="font-medium text-gray-900 dark:text-white">{t_template.name}</h4>
                  <p className="text-sm text-gray-500 mt-1">{t_template.description}</p>
                  <pre className="mt-2 text-xs font-mono bg-gray-50 dark:bg-gray-800 p-2 rounded max-h-44 overflow-auto">{t_template.config}</pre>
                </div>
                {isAdmin && (
                  <div className="flex flex-col gap-2 ml-4">
                    <Button size="sm" variant="secondary" onClick={() => setEditingTemplateId(t_template.id)} data-testid={`external-template-edit-${t_template.id}`}>
                      <Edit2 className="w-4 h-4" />
                    </Button>
                    {/* Stable test hook for async template list rendering. */}
                    <Button
                      size="sm"
                      variant="danger"
                      data-testid={`external-template-delete-${t_template.id}`}
                      onClick={() => { if (confirm(t('notificationProviders.deleteTemplateConfirm'))) deleteTemplateMutation.mutate(t_template.id); }}
                    >
                      <Trash2 className="w-4 h-4" />
                    </Button>
                  </div>
                )}
              </Card>
            ))}
            {externalTemplates?.length === 0 && (
              <div className="text-sm text-gray-500">{t('notificationProviders.noExternalTemplates')}</div>
            )}
          </div>
        </div>
      )}

      {isAdding && (
        <Card className="p-6 mb-6 border-blue-500 border-2">
          <h3 className="text-lg font-medium mb-4">{t('notificationProviders.addNewProvider')}</h3>
          <ProviderForm
            isAdmin={isAdmin}
            onClose={() => setIsAdding(false)}
            onSubmit={(data) => createMutation.mutate(data)}
          />
        </Card>
      )}

      <div className="grid gap-4">
        {providers?.map((provider) => (
          <Card key={provider.id} className="p-4" data-testid={`provider-row-${provider.id}`}>
            {editingId === provider.id && !isUnsupportedProviderType(provider.type) ? (
              <ProviderForm
                initialData={provider}
                isAdmin={isAdmin}
                onClose={() => setEditingId(null)}
                onSubmit={(data) => updateMutation.mutate({ id: provider.id, data })}
              />
            ) : (
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-4">
                  <div className={`p-2 rounded-full ${provider.enabled ? 'bg-green-100 text-green-600' : 'bg-gray-100 text-gray-400'}`}>
                    <Bell className="w-5 h-5" />
                  </div>
                  <div>
                    <h3 className="font-medium text-gray-900 dark:text-white">{provider.name}</h3>
                    {updateIndicatorId === provider.id && (
                      <span className="text-xs text-green-600" data-testid={`provider-update-indicator-${provider.id}`}>
                        {t('common.saved')}
                      </span>
                    )}
                    {isUnsupportedProviderType(provider.type) && (
                      <div className="mt-2 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span
                            className="text-xs font-semibold bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-200 px-2 py-0.5 rounded"
                            data-testid={`provider-deprecated-status-${provider.id}`}
                          >
                            {t('notificationProviders.deprecatedReadOnly')}
                          </span>
                          <span
                            className="text-xs font-semibold bg-gray-200 text-gray-700 dark:bg-gray-700 dark:text-gray-200 px-2 py-0.5 rounded"
                            data-testid={`provider-nondispatch-status-${provider.id}`}
                          >
                            {t('notificationProviders.nonDispatch')}
                          </span>
                        </div>
                        <p
                          className="text-xs text-gray-600 dark:text-gray-300"
                          data-testid={`provider-deprecated-message-${provider.id}`}
                        >
                          {t('notificationProviders.deprecatedProviderMessage')}
                        </p>
                      </div>
                    )}
                    <div className="text-sm text-gray-500 dark:text-gray-400 flex items-center gap-2">
                      <span className="uppercase text-xs font-bold bg-gray-100 dark:bg-gray-700 px-2 py-0.5 rounded">
                        {provider.type}
                      </span>
                      <span className="truncate max-w-xs opacity-50">{provider.url || (provider.has_url ? t('permissions.hiddenForRole') : '')}</span>
                    </div>
                  </div>
                </div>

                <div className="flex items-center gap-2">
                  {isAdmin && !isUnsupportedProviderType(provider.type) && (
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => testMutation.mutate({ ...provider, type: normalizeProviderType(provider.type) })}
                      isLoading={testMutation.isPending}
                      title={t('notificationProviders.sendTest')}
                      aria-label={t('notificationProviders.sendTest')}
                    >
                      <Send className="w-4 h-4" />
                    </Button>
                  )}
                  {isAdmin && !isUnsupportedProviderType(provider.type) && (
                    <Button variant="secondary" size="sm" onClick={() => setEditingId(provider.id)} aria-label={t('common.edit')}>
                      <Edit2 className="w-4 h-4" />
                    </Button>
                  )}
                  {isAdmin && (
                    <Button
                      variant="danger"
                      size="sm"
                      onClick={() => {
                        if (confirm(t('notificationProviders.deleteConfirm'))) deleteMutation.mutate(provider.id);
                      }}
                      aria-label={t('common.delete')}
                    >
                      <Trash2 className="w-4 h-4" />
                    </Button>
                  )}
                </div>
              </div>
            )}
          </Card>
        ))}

        {providers?.length === 0 && !isAdding && (
          <div className="text-center py-12 text-gray-500 bg-gray-50 dark:bg-gray-800 rounded-lg border-2 border-dashed border-gray-200 dark:border-gray-700">
            {t('notificationProviders.noProviders')}
          </div>
        )}
      </div>
    </div>
  );
};

export default Notifications;
