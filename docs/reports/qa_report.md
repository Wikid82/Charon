# QA Report: Per-Host Basic Auth

- Branch: `feat/per-host-basic-auth` (draft PR #2262 into `development`), head `bc9ee3e26`
- Date: 2026-12-14
- Scope: issue #2247 (per-host basic auth) plus #2258 (Caddyfile `basic_auth` import), the 12 feature commits
  `a89aacc7d..de4cc2723`, and three `chore` commits pushed to the PR branch while this audit ran
  (`6db9a53c0` jsonparser/renovate, `da6e836f9` prettier, `bc9ee3e26` Dockerfile toolchain refresh). All gates
  below ran on `bc9ee3e26`; the E2E image was rebuilt after the Dockerfile change.
- Verdict: **READY, with one recommended in-PR fix (low)**. Every Definition of Done gate passes. One low-severity
  gap in the PR's own redaction fix (commit 10) should be closed before merge (finding F-1). The gitleaks hook in the
  manual `security-full` group fails, but only on findings that predate this PR or sit in local untracked
  artifacts (finding F-2).

## Definition of Done results

| # | Gate | Result | Detail |
|---|---|---|---|
| 1 | Targeted E2E (`tests/core/proxy-host-basic-auth.spec.ts`, firefox) | PASS | 11/11 (setup + E1-E10), on a freshly rebuilt E2E image |
| 1.5 | GORM security scan (`--check`) | PASS | 0 critical, 0 high, 0 medium, 3 info (pre-existing index suggestions) |
| 2 | Local patch coverage preflight | PASS | Overall 97.4% (453/465), backend 97.0% (393/405), frontend 100% (60/60); strict 90% threshold |
| 3a | CodeQL Go (`lefthook run codeql`) | PASS | 1 result, pre-existing reviewed suppression (`auth_handler.go:210`, cookie-secure); 0 blocking |
| 3b | CodeQL JS | PASS | 0 results |
| 3c | Trivy image scan (fresh `charon:local` from HEAD, CRITICAL/HIGH) | PASS | 0 findings with `.trivyignore`; see suppression check below |
| 4 | `lefthook run pre-commit --all-files` | PASS | 23/23 hooks; semgrep 0 findings; eslint 0 errors (100 pre-existing warnings) |
| 4b | `lefthook run security-full` | **FAIL (pre-existing, not PR-caused)** | gorm-scan PASS, security-scan (govulncheck) PASS, semgrep full tree PASS (444 rules, 3313 files, 0 findings); gitleaks FAIL, see F-2 |
| 5 | `make lint-backend` (full config, gosec incl. tests), run last | PASS | 0 issues. `lint-agent` / `lint-plugins` skipped: no `agent/` or `plugins/` changes |
| 6a | Backend coverage (`scripts/go-test-coverage.sh`) | PASS | Statements 94.5%, lines 93.4% (min 87); 0 failing packages |
| 6b | Frontend coverage (`scripts/frontend-test-coverage.sh`) | PASS | Lines 93.32%, statements 92.14%, branches 87.32%, functions 89.25%; 425 files, 5294 tests passed, 0 failed |
| 7 | Frontend type-check | PASS | `npm run type-check` clean |
| 8 | Builds | PASS | `go build ./...` and `npm run build` (initial-chunk check passes) |
| 9 | Clean-up | PASS | No `fmt.Print*`, `console.log`, `debugger`, TODO or commented-out code added in non-test code |

Uncovered changed lines (non-blocking, all defensive fallbacks): `services/proxyhost_basic_auth.go:42` (`Error()`),
`:88-89` (bcrypt failure wrap); `models/proxy_host_basic_auth.go:62-63` (bcrypt failure wrap);
`caddy/importer_basic_auth.go:236-237, 269-270, 273-274, 280` (re-marshal failure, type-assertion fallbacks).

## Security verification

- Hash never serialized: `BasicAuthPasswordHash` is `json:"-"` (`models/proxy_host.go:46`); GORM scan Pattern 5 clean.
- All seven import preview responses go through `previewJSON` (`import_handler.go:207, 261, 381, 387, 420, 579, 654`).
  `raw_json` account passwords are redacted at any depth. `ImportSession` (`parsed_data`, which keeps the hash for
  Commit) is never serialized directly: every session response is a hand-built `gin.H`.
- No hash or password in any log call in the changed non-test code.
- `keyChangesProtectedHostFields` (`proxy_host_handler.go:1351-1359`) now covers `ForwardAuthEnabled` and all three
  gate fields, as agreed (F5).
- The scanner exclusion added for `backend/internal/caddy/testdata/import_basic_auth_adapted.json` (`lefthook.yml`,
  `.semgrepignore`) covers that one fixture only; it holds a throwaway cost-14 bcrypt hash captured from Caddy.
  Acceptable.

### SECURITY.md "Known Vulnerabilities"

- The three tracked entries (go-jose v3 in bundled Caddy, Alpine SQLite CLI, BusyBox) are base-image or
  bundled-binary CVEs. None overlaps with this feature, and the PR does not touch them.
- No `SECURITY.md` entry is needed for the two `fix(security):` commits (`f7fc5ae89`, `899d07c27`). They fix
  exposures in code added by this same, unreleased PR (`basic_auth_password_hash` did not exist before it).
  `SECURITY.md` lists only open risks in shipped code, so the reasoning holds.
- Suppression check (no suppression files changed in this PR; done as part of the full audit): Trivy and Grype with
  suppressions disabled still report `CVE-2026-116587`/`GHSA-mgcc-cww5-fp2q` (HIGH), `CVE-2026-119586` (SQLite),
  `CVE-2026-38753/38754/38755` (BusyBox). `CVE-2026-116585`/`116586` are still present but Trivy now rates them
  MEDIUM. No stale entries; expiries are 2027-01-01.

## Findings

### F-1 (Low, recommended fix in this PR): the legacy base64 hash form is not redacted from the echoed Caddyfile

- Where: `backend/internal/caddy/importer_basic_auth.go:211-218` (`ImportResult.RedactCaddyfile`), used for
  `caddyfile_content` in `GetPreview` (`backend/internal/api/handlers/import_handler.go:208, 262`).
- What: `RedactCaddyfile` replaces only `host.BasicAuthPasswordHash`, which is the decoded `$2a$...` hash.
  `importedBasicAuthHash` (`:176-189`) also maps a supported case (spec §3.8.3 row 3): the legacy form, where the
  Caddyfile holds the base64 encoding of the hash. That base64 text is never replaced, so the echoed
  `caddyfile_content` still carries a trivially decodable copy of the stored gate hash.
- Evidence: a throwaway probe test (deleted afterwards) fed `RedactCaddyfile` a Caddyfile with
  `alice <base64(goldenBasicAuthHash)>` and a host carrying the decoded hash. The base64 string was still present in
  the output. The existing test `TestImportResult_RedactCaddyfileReplacesEveryHash` covers only the `$2a$` form.
- Impact: admin-only route, the admin's own upload. Same class as #2260, but this is a gap in commit 10's own fix
  for a mapping the PR itself added.
- Fix (`backend-dev`): in `RedactCaddyfile`, also replace `base64.StdEncoding.EncodeToString([]byte(hash))` for each
  host. Better still, redact every `basic_auth` account password in the text, mapped or not, to match the
  `raw_json` redaction. Add a test case for the legacy base64 form.
- Related, not blocking: hashes of unmapped `basic_auth` blocks (several accounts, argon2id, path-scoped) are also
  echoed unchanged in `caddyfile_content`, while `raw_json` redacts them. Charon never stores those, so this is
  just the admin's own upload echoed back. Fold it into the same fix if cheap, or track it under #2260.

### F-2 (Info, pre-existing, not PR-caused): the gitleaks hook in `security-full` fails

- `scripts/pre-commit-hooks/gitleaks-tuned-scan.sh` reported 570 matches. 403 of them are in untracked or ignored
  local artifacts (`.claude/worktrees/`, `playwright-output/`, `.env/`, `codeql-db-js/`, `playwright/.auth/`).
  The other 167 are in tracked files and all predate this PR.
- The only matches in PR-touched files are pre-existing lines whose line numbers shifted:
  `pushoverUserKeyPlaceholder` in all 28 `frontend/src/locales/*/translation.json` (2026-03/2026-10) and
  `"api_key_prefix": "charon_Ab3dE"` at `docs/api.md:475, 501` (2026-12-06). None is a real secret.
- No CI workflow runs gitleaks. Suggested follow-up (separate chore, out of scope): limit the tuned scan to
  `git ls-files` and add a `.gitleaksignore` for the known placeholders, so the manual group can pass.

### Observations (non-blocking)

- O-1: Three `chore` commits were pushed to the PR branch during this audit (head moved from `de4cc2723` to
  `bc9ee3e26`). All gates were re-run or ran after that.
- O-2: `SECURITY.md`, `.trivyignore` and `.grype.yaml` still call `CVE-2026-116585`/`116586` HIGH. Trivy now
  rates them MEDIUM. Fix that wording at the 2027-01-01 review.
- O-3: Deferred items #2260 (general `raw_json` echo) and #2261 (`extractHandlers` reads only the first subroute
  route) are still accurately scoped as not in this PR. The new basic-auth scanner walks the whole tree and does not
  depend on #2261.
