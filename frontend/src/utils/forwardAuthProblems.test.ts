import { describe, expect, it } from 'vitest'

import { forwardAuthProblemMessage } from './forwardAuthProblems'

import type { ForwardAuthProblem } from '../api/forwardAuth'
import type { TFunction } from 'i18next'

const t = ((key: string) => `translated:${key}`) as unknown as TFunction

describe('forwardAuthProblemMessage', () => {
  it.each([
    ['cookie_domain_missing', 'security.forwardAuth.problems.cookieDomainMissing'],
    ['cookie_domain_invalid', 'security.forwardAuth.problems.cookieDomainInvalid'],
    ['public_url_missing', 'security.forwardAuth.problems.publicUrlMissing'],
    ['public_url_outside_cookie_domain', 'security.forwardAuth.problems.publicUrlOutsideCookieDomain'],
    ['split_deployment_unsupported', 'security.forwardAuth.problems.splitDeploymentUnsupported'],
  ] as const)('translates the %s problem', (code, key) => {
    const problem: ForwardAuthProblem = { code, message: 'server text' }
    expect(forwardAuthProblemMessage(problem, t)).toBe(`translated:${key}`)
  })

  it('falls back to the server message for a code this build does not know', () => {
    const problem = { code: 'future_code', message: 'server text' } as unknown as ForwardAuthProblem
    expect(forwardAuthProblemMessage(problem, t)).toBe('server text')
  })
})
