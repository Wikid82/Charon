import { ShieldCheck } from 'lucide-react';
import { useId, useState } from 'react';
import { useTranslation } from 'react-i18next';

import { forwardAuthMismatchHostNames, forwardAuthSettingsErrorMessage } from '../../api/errorBody';
import { useAuth } from '../../hooks/useAuth';
import { useForwardAuthStatus, useUpdateForwardAuth } from '../../hooks/useForwardAuth';
import { forwardAuthProblemMessage } from '../../utils/forwardAuthProblems';
import { Alert } from '../ui/Alert';
import { Badge } from '../ui/Badge';
import { Button } from '../ui/Button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '../ui/Card';
import { Input } from '../ui/Input';
import { Skeleton } from '../ui/Skeleton';

/**
 * Security page card for the sign-in gateway: the cookie domain, the readiness problems and the number of hosts
 * protected by it. Only administrators read or change it, so other users never see the card.
 */
export function ForwardAuthCard() {
  const { t } = useTranslation();
  const { user } = useAuth();
  const isAdmin = user?.role === 'admin';
  const fieldId = useId();
  const errorId = useId();
  const { data, isLoading, isError } = useForwardAuthStatus({ enabled: isAdmin });
  const updateMutation = useUpdateForwardAuth();
  // Null until the administrator types; the saved domain is shown otherwise.
  const [draft, setDraft] = useState<string | null>(null);

  if (!isAdmin) {
    return null;
  }

  const busy = updateMutation.isPending;
  const fieldValue = draft ?? data?.cookie_domain ?? '';
  const errorText = updateMutation.error
    ? (forwardAuthSettingsErrorMessage(updateMutation.error, t) ?? t('security.forwardAuth.saveFailed'))
    : null;
  const mismatchHosts = forwardAuthMismatchHostNames(updateMutation.error);

  const handleSave = () => {
    updateMutation.mutate(fieldValue.trim(), { onSuccess: () => setDraft(null) });
  };

  let body: React.ReactNode;
  if (isLoading) {
    body = <Skeleton className="h-24 w-full" data-testid="forward-auth-skeleton" />;
  } else if (isError || !data) {
    body = <p className="text-sm text-content-secondary">{t('security.forwardAuth.loadError')}</p>;
  } else {
    body = (
      <div className="space-y-4">
        <div className="flex flex-wrap items-center gap-2 text-sm text-content-secondary">
          <Badge variant={data.ready ? 'success' : 'warning'}>
            {data.ready ? t('security.forwardAuth.ready') : t('security.forwardAuth.notReady')}
          </Badge>
          <span>{t('security.forwardAuth.protectedHosts', { count: data.protected_hosts })}</span>
          <span>
            {t('security.forwardAuth.publicUrl', {
              url: data.public_url || t('security.forwardAuth.publicUrlNone'),
            })}
          </span>
        </div>

        {!data.ready && data.problems.length > 0 && (
          <Alert variant="warning" title={t('security.forwardAuth.problemsTitle')}>
            <ul className="list-disc space-y-1 pl-5">
              {data.problems.map((problem) => (
                <li key={problem.code}>{forwardAuthProblemMessage(problem, t)}</li>
              ))}
            </ul>
          </Alert>
        )}

        <form
          className="space-y-3"
          onSubmit={(event) => {
            event.preventDefault();
            handleSave();
          }}
        >
          <Input
            id={fieldId}
            label={t('security.forwardAuth.fieldLabel')}
            value={fieldValue}
            disabled={busy}
            spellCheck={false}
            autoComplete="off"
            placeholder="example.com"
            helperText={t('security.forwardAuth.fieldHint')}
            error={errorText ?? undefined}
            errorTestId={errorId}
            aria-describedby={errorText ? errorId : undefined}
            onChange={(event) => setDraft(event.target.value)}
          />
          {mismatchHosts.length > 0 && (
            <ul className="text-sm text-content-secondary list-disc pl-5" data-testid="forward-auth-mismatch-hosts">
              {mismatchHosts.map((name) => (
                <li key={name}>{name}</li>
              ))}
            </ul>
          )}
          {updateMutation.isSuccess && (
            <p role="status" className="text-sm text-content-secondary">
              {t('security.forwardAuth.saved')}
            </p>
          )}
          <Button type="submit" disabled={busy}>
            {t('security.forwardAuth.save')}
          </Button>
        </form>
      </div>
    );
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ShieldCheck className="h-5 w-5" aria-hidden="true" />
          {t('security.forwardAuth.title')}
        </CardTitle>
        <CardDescription>{t('security.forwardAuth.description')}</CardDescription>
      </CardHeader>
      <CardContent>{body}</CardContent>
    </Card>
  );
}
