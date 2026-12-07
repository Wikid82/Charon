import type { ForwardAuthProblem } from '../api/forwardAuth';
import type { TFunction } from 'i18next';

/** Locale key of the sentence that explains each readiness problem, keyed by the server's `code`. */
const PROBLEM_KEYS: Readonly<Record<string, string>> = {
  cookie_domain_missing: 'security.forwardAuth.problems.cookieDomainMissing',
  cookie_domain_invalid: 'security.forwardAuth.problems.cookieDomainInvalid',
  public_url_missing: 'security.forwardAuth.problems.publicUrlMissing',
  public_url_outside_cookie_domain: 'security.forwardAuth.problems.publicUrlOutsideCookieDomain',
  split_deployment_unsupported: 'security.forwardAuth.problems.splitDeploymentUnsupported',
};

/**
 * Translated explanation of a readiness problem. Unknown codes fall back to the server's English message.
 * @param problem - A problem from the sign-in gateway status
 * @param t - The translation function of the calling component
 */
export function forwardAuthProblemMessage(problem: ForwardAuthProblem, t: TFunction): string {
  const key = PROBLEM_KEYS[problem.code];
  return key ? t(key) : problem.message;
}
