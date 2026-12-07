import { isAxiosError } from 'axios'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useAuth } from '../../hooks/useAuth'
import { useApiRateLimit, useUpdateApiRateLimit } from '../../hooks/useSecurity'
import { useSeedOnChange } from '../../hooks/useSeedOnChange'
import { toast } from '../../utils/toast'
import { Alert } from '../ui/Alert'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '../ui/Card'
import { Input } from '../ui/Input'
import { Skeleton } from '../ui/Skeleton'

import type {
  ApiRateLimitBounds,
  ApiRateLimitBudget,
  ApiRateLimitField,
  ApiRateLimitSource,
  ApiRateLimitUpdate,
} from '../../api/security'

/** Budget fields in display order. */
const FIELDS: readonly ApiRateLimitField[] = ['requests', 'window_sec', 'burst']

/** Translation keys of each field's label. */
const FIELD_LABEL_KEYS = {
  requests: 'apiRateLimit.requests',
  window_sec: 'apiRateLimit.window',
  burst: 'apiRateLimit.burst',
} as const satisfies Record<ApiRateLimitField, string>

/** The backend bounds key holding each field's inclusive maximum. */
const BOUND_KEYS = {
  requests: 'max_requests',
  window_sec: 'max_window_sec',
  burst: 'max_burst',
} as const satisfies Record<ApiRateLimitField, keyof ApiRateLimitBounds>

/** Test ids of each input; the E2E suite addresses the fields by these. */
const TEST_IDS = {
  requests: 'api-rate-limit-requests',
  window_sec: 'api-rate-limit-window',
  burst: 'api-rate-limit-burst',
} as const satisfies Record<ApiRateLimitField, string>

/** Translation keys of each source badge. */
const SOURCE_LABEL_KEYS = {
  default: 'apiRateLimit.sources.default',
  environment: 'apiRateLimit.sources.environment',
  setting: 'apiRateLimit.sources.setting',
} as const satisfies Record<ApiRateLimitSource, string>

/**
 * One budget field as the user edits it. `touched` marks a field the user changed, so only those are sent (an
 * untouched field stays as it is on the server). `clear` marks a field set to "Use default", sent as null.
 */
interface FieldDraft {
  text: string
  touched: boolean
  clear: boolean
}

type Drafts = Record<ApiRateLimitField, FieldDraft>

/** Validation message per field for a draft the client cannot send. The backend checks the range. */
type FieldErrors = Partial<Record<ApiRateLimitField, string>>

const untouched = (value: number): FieldDraft => ({ text: String(value), touched: false, clear: false })

/** Drafts that show the budget in force, with nothing changed yet. */
const draftsFrom = (budget: ApiRateLimitBudget): Drafts => ({
  requests: untouched(budget.requests),
  window_sec: untouched(budget.window_sec),
  burst: untouched(budget.burst),
})

/** Parses a field as a whole number; returns null for anything else, including a blank field. */
const parseWholeNumber = (text: string): number | null => {
  const trimmed = text.trim()
  return /^\d+$/.test(trimmed) ? Number(trimmed) : null
}

/**
 * Builds the save body from the edited fields. Untouched fields are left out, cleared fields are sent as null,
 * and edited numbers are sent as numbers. A field that is not a whole number is reported in `errors` instead.
 */
const buildUpdate = (drafts: Drafts, invalidMessage: string): { update: ApiRateLimitUpdate; errors: FieldErrors } => {
  const update: ApiRateLimitUpdate = {}
  const errors: FieldErrors = {}
  for (const field of FIELDS) {
    const draft = drafts[field]
    if (!draft.touched) continue
    if (draft.clear) {
      update[field] = null
      continue
    }
    const value = parseWholeNumber(draft.text)
    if (value === null) {
      errors[field] = invalidMessage
      continue
    }
    update[field] = value
  }
  return { update, errors }
}

/** The server's own message for a refused save, so the backend's range wording reaches the user unchanged. */
const saveErrorMessage = (err: unknown, fallback: string): string => {
  return isAxiosError<{ error?: unknown }>(err) && typeof err.response?.data?.error === 'string' ? err.response.data.error : fallback;
}

/**
 * Admin card on the rate limiting page that shows the management API budget, where each value comes from, and
 * lets the administrator save or clear each value. Other users never see it, because the budget API refuses them.
 */
export function ApiRateLimitCard() {
  const { t } = useTranslation()
  const { user } = useAuth()
  const isAdmin = user?.role === 'admin'
  const { data: budget, isLoading, isError } = useApiRateLimit({ enabled: isAdmin })
  const updateMutation = useUpdateApiRateLimit()
  const [drafts, setDrafts] = useState<Drafts | null>(null)
  const [fieldErrors, setFieldErrors] = useState<FieldErrors>({})

  useSeedOnChange(budget, (loaded) => {
    setDrafts(draftsFrom(loaded))
    setFieldErrors({})
  })

  if (!isAdmin) {
    return null
  }

  const handleEdit = (field: ApiRateLimitField, change: Partial<FieldDraft>) => {
    setDrafts((prev) => (prev ? { ...prev, [field]: { ...prev[field], touched: true, ...change } } : prev))
    setFieldErrors((prev) => ({ ...prev, [field]: undefined }))
  }

  const handleSave = () => {
    if (!drafts) return
    const { update, errors } = buildUpdate(drafts, t('apiRateLimit.invalidValue'))
    setFieldErrors(errors)
    if (Object.keys(errors).length > 0 || Object.keys(update).length === 0) return

    updateMutation.mutate(update, {
      onSuccess: (saved) => {
        setDrafts(draftsFrom(saved))
        toast.success(t('apiRateLimit.saved'))
      },
    })
  }

  const busy = updateMutation.isPending
  const anyEdit = drafts ? FIELDS.some((field) => drafts[field].touched) : false

  let body: React.ReactNode
  if (isLoading) {
    body = <Skeleton className="h-24 w-full" data-testid="api-rate-limit-skeleton" />
  } else if (isError || !budget || !drafts) {
    body = <p className="text-sm text-content-secondary">{t('apiRateLimit.loadError')}</p>
  } else {
    const lowRate = budget.requests < budget.window_sec
    const saveError = updateMutation.error
      ? saveErrorMessage(updateMutation.error, t('apiRateLimit.saveFailed'))
      : null

    body = (
      <form
        className="space-y-4"
        noValidate
        onSubmit={(event) => {
          event.preventDefault()
          handleSave()
        }}
      >
        {!budget.enabled && <p className="text-sm text-content-muted">{t('apiRateLimit.disabledNote')}</p>}

        {lowRate && (
          <Alert variant="warning" data-testid="api-rate-limit-low-rate">
            {t('apiRateLimit.lowRateWarning')}
          </Alert>
        )}

        {saveError && (
          <Alert variant="error" data-testid="api-rate-limit-error">
            {saveError}
          </Alert>
        )}

        <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
          {FIELDS.map((field) => {
            const draft = drafts[field]
            const source = budget.sources[field]
            const label = t(FIELD_LABEL_KEYS[field])
            const canUseDefault = !draft.clear && (source === 'setting' || draft.touched)
            return (
              <div key={field} className="space-y-2">
                <Input
                  label={label}
                  type="number"
                  inputMode="numeric"
                  min={1}
                  max={budget.bounds[BOUND_KEYS[field]]}
                  value={draft.clear ? '' : draft.text}
                  placeholder={draft.clear ? t('apiRateLimit.pendingDefault') : undefined}
                  disabled={busy}
                  onChange={(event) => handleEdit(field, { text: event.target.value, clear: false })}
                  helperText={t('apiRateLimit.range', { max: budget.bounds[BOUND_KEYS[field]] })}
                  error={fieldErrors[field]}
                  errorTestId={`${TEST_IDS[field]}-error`}
                  data-testid={TEST_IDS[field]}
                />
                <div className="flex items-center justify-between gap-2">
                  <Badge variant={source === 'setting' ? 'primary' : 'default'} size="sm" data-testid={`${TEST_IDS[field]}-source`}>
                    {t(SOURCE_LABEL_KEYS[source])}
                  </Badge>
                  <Button
                    type="button"
                    variant="secondary"
                    size="sm"
                    disabled={busy || !canUseDefault}
                    onClick={() => handleEdit(field, { text: '', clear: true })}
                    aria-label={t('apiRateLimit.useDefaultFor', { field: label })}
                  >
                    {t('apiRateLimit.useDefault')}
                  </Button>
                </div>
              </div>
            )
          })}
        </div>

        <div className="flex justify-end">
          <Button type="submit" isLoading={busy} disabled={!anyEdit} data-testid="api-rate-limit-save">
            {t('apiRateLimit.save')}
          </Button>
        </div>
      </form>
    )
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('apiRateLimit.title')}</CardTitle>
        <CardDescription>{t('apiRateLimit.description')}</CardDescription>
      </CardHeader>
      <CardContent>{body}</CardContent>
    </Card>
  )
}
