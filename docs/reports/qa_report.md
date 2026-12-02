# QA Report: Restore Tables by Column Name and Limit Restore Checks

- Branch: `fix/backup-restore-handling` (11 commits on `origin/development` `315cfd1fe`, head `8bc2c1a11`)
- Date: 2026-12-02
- Scope: restore checks bounded by a fixed total size and entry count, restored tables copied by column name, the
  unused two-step restore removed, certificate deletes during a backup answered with 409 and `Retry-After`, S3
  destinations without TLS need a deliberate opt-in and show a note, temp-file guards for the remaining backend test
  packages, local E2E data directory size, docs
- Closes: #2044, #2077, #2049, #1448, #2050, #2055
- Verdict: **PASS** after QA fixes. Every gate is green. The QA changes (three full-lint findings and one new backend
  test, listed below) are left for the main session to commit.

## Commits reviewed

| Commit | Subject | Body |
| --- | --- | --- |
| `8928a4ce1` | `test: cover the note on S3 destinations without TLS` | empty |
| `f3f893a3c` | `refactor: remove the unused two-step restore` | empty |
| `ef34b7f03` | `test: guard the remaining backend test packages against leftover temp files` | empty |
| `c0b7c4e7b` | `fix: limit restore validation work` | one line |
| `ed80ca14b` | `fix: copy restored tables by column name` | empty |
| `1f74a3981` | `fix: answer certificate deletes during a backup with a conflict` | empty |
| `37c6681fa` | `fix: require a deliberate choice to send S3 backups without TLS` | empty |
| `11fd1a0f9` | `fix: show when S3 backup targets send archives without TLS` | empty |
| `9e92b4002` | `test: give the local E2E data directory more room` | empty |
| `72c016d4e` | `test: enable the S3 note cases and remove the backups certificate delete creates` | empty |
| `8bc2c1a11` | `docs: describe restore limits, certificate deletes during a backup and S3 destinations without TLS` | empty |

No subject carries a `(security)` scope, a `!` marker or a `BREAKING CHANGE` footer. History is linear on the tip of
`origin/development`. The branch was rebased from `8ca2e058e` to `315cfd1fe` while QA ran; `git range-diff` shows all
11 patches unchanged, and the E2E, coverage and lint gates below were run (or re-run) on the rebased head.

## Gates

| # | Gate | Result |
| --- | --- | --- |
| 1 | Playwright, firefox: `tests/tasks/backups-remote-targets.spec.ts`, `tests/core/certificates.spec.ts` | PASS, 90/90 (run on the old base and again on a rebuilt image of the rebased head) |
| 1.5 | GORM scan `./scripts/scan-gorm-security.sh --check` | PASS, 0 critical, 0 high, 0 medium, 2 info |
| 2 | Local patch report (`origin/development...HEAD`, fresh coverage inputs) | PASS, overall 91.5%, backend 91.2%, frontend 100% |
| 3a | CodeQL Go + JS (`lefthook run codeql --all-files`, CLI 2.27.5) | PASS, JS 0 results, Go 1 pre-existing suppressed result (`auth_handler.go`, not in this PR) |
| 3b | Trivy filesystem (CRITICAL,HIGH) | PASS for tracked files: `backend/go.mod`, `agent/go.mod`, `plugins/powerdns/go.mod`, `frontend/package-lock.json`, `docs-site/requirements.txt` all 0 |
| 3c | Trivy image `charon:local` (CRITICAL,HIGH) | PASS under repo policy: 3 HIGH in third-party binaries (go-jose in `caddy`, pgproto3 in `crowdsec`/`cscli`), all already listed in `.trivyignore` and `.grype.yaml`, none introduced here |
| 4 | `lefthook run pre-commit --all-files` | PASS, 20/20 hooks (warnings only, all in files outside this PR) |
| 5 | `make lint-backend` (full config, gosec on all files), run last | PASS after QA fixes, 0 issues. `agent/` not changed, so `make lint-agent` not needed |
| 6 | Coverage | PASS. Backend 94.3% statements / 93.3% lines. Frontend 92.91% lines, 92.06% statements, 86.89% branches |
| 7 | `npm run type-check` | PASS |
| 8 | `go build ./...`, `npm run build` | PASS |
| 9 | Full suites | PASS. All backend packages; frontend 381 files, 4749 tests, 0 failures; `internal/services` re-run in full after QA edits |
| 10 | Clean-up scan of the PR diff (debug prints, `.only`, skips, TODOs) | PASS, none found |

Gotify token review: not applicable, no notification code, logs or fixtures changed.

## QA fixes (uncommitted)

| File | Change | Fold into |
| --- | --- | --- |
| `backend/internal/services/backup_service_rehydrate_test.go` | name the results of `validateRestoreSnapshot` (gocritic `unnamedResult`) | `f3f893a3c` refactor: remove the unused two-step restore |
| `backend/internal/services/backup_service.go` (`rehydrateOnConnection`) | `if err = tx.Exec(...)` for the table clear and column copy, so `err` is not shadowed (govet `shadow`) | `ed80ca14b` fix: copy restored tables by column name |
| `backend/internal/services/backup_service.go` (`extractDatabaseFromBackupWithSizes`) | entry-count check uses `countErr` (govet `shadow`; `err =` trips gocritic `sloppyReassign`) | `c0b7c4e7b` fix: limit restore validation work |
| `backend/internal/services/backup_restore_safe_limits_test.go` | new `TestRestoreLimits_EveryPassRefusesTooManyFiles`: the checksum pass, the database extraction and the zip apply each refuse too many files on their own | `c0b7c4e7b` fix: limit restore validation work |

The pre-commit hook runs only the fast lint config, so these three lint findings would have failed CI's full
`golangci-lint` run without blocking a local commit.

## Review notes

- Restore column copy: the table name is passed to `pragma_table_info` as a bound parameter, column names come from
  SQLite's own schema and are quoted through `quoteSQLiteIdentifier`. A column-set mismatch refuses the live copy and
  falls back to the restart path.
- Restore limits: the manifest size cap, entry count and per-pass total are checked before an entry is read, and the
  running total cannot overflow.
- S3 without TLS: the server refuses `use_ssl: false` without `allow_unencrypted` (`s3_tls_required`), targets saved
  before the rule are flagged at start-up, and the UI shows the opt-in and the note.
- Certificate delete during a backup: 409 with `error_code: backup_in_progress` and `Retry-After: 5`.

## Findings outside this PR

| Severity | Finding | Suggested action |
| --- | --- | --- |
| Low | Stale worktree checkouts under `.claude/worktrees/` (`fix-banner-image`, `fix-renovate-gin-lookup`) hold old lockfiles and a local key, which add noise to Trivy filesystem scans. Untracked; not in git. | Remove them locally, or exclude `.claude/worktrees` in the Trivy skill's skip list. |
| Info | `codeql-suppressions.yml` entry for `go/cookie-secure-not-set` has a review date of 2026-12-05. | Re-review on schedule. |
