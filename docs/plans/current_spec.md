# CI Reliability Bundle: Flaky DNS Test, Toolchain Determinism, Security Shard Balance, Scanner Coverage, Suppression Expiry

Status: DRAFT (revision 2), for supervisor re-review. Date: 2026-12-05.
Base: `development` at `2fa7ae8fd`. No worktrees.

Revision 2 addresses supervisor review 1:

- **B1:** label-anchored date parsing for `.trivyignore` and case-insensitive parsing for `SECURITY.md`, with the
  bats cases the review asked for (§3.5).
- **S1:** the old commit 7 is split into commit 8 (run the scanners locally and fix findings) and commit 9 (CI
  wiring plus coverage guard).
- **S2:** the old F3 is now commit 2. The old F5 is an orchestrator step (§6). F4 is re-rated medium.
- **S3:** the `network` package lookup seam gets the same `ctx.Err()` fix and becomes the single shared helper
  (§2.1, §3.1).
- **S4:** `:latest` is published from same-repo PR builds. Flagged in §2.2 and listed as follow-up F6.
- **S5:** pin-bot fallback and rollback wording corrected (§2.2, §6).
- **Nits:** 8 grype entries, a strict `.trivyignore` line classifier, the canary rollback wording, and a narrower
  CodeQL staging set.

Commits are renumbered 1-10.

| | |
| --- | --- |
| **Branch** | `fix/ci-reliability-bundle` |
| **PR title** | `fix(ci): harden CI reliability, scanner coverage and build determinism` |
| **PR target** | `development` (medium/large fix per CLAUDE.md branching strategy; never commit directly to `development`) |
| **Closes** | #1483, #1506, #2091, #2112, #2119 |
| **Related, not closed** | #1979 (suppression list drift), #2110 (stale pin, race fixed separately) |

Commit prefix rule for this PR: every commit is `fix(ci): <subject>`. None of these changes are user-facing and none is
a security fix, so the `(security)` scope is **not** used.

Previous spec (Cosign v3, PR #2164, merged) archived to
`docs/plans/archive/2026-12-03_cosign-v3-signed-release-assets-2164_spec.md`.

---

## 1. Introduction

Five CI and tooling issues, all our own findings, bundled into one PR with one ordered commit (or two) per issue.

| Issue | Sev. | One-line goal |
| --- | --- | --- |
| #1506 | medium | `TestResolveAllowedIP_Timeout` never flakes again. Every SSRF-guarded DNS lookup (`utils` and `network`) refuses to start on a dead context, and the sibling non-asserting timeout subtest is fixed |
| #2112 | medium | Two builds of the same toolchain key produce the same digest; a CI canary proves it on every build |
| #2091 | medium | Security E2E shard 1 stops carrying about 2.8 times the load of shards 2 and 3 |
| #1483 | low | Every Go module in `go.work` (`backend`, `agent`, `plugins/powerdns`) is covered by every scanner, locally and in CI |
| #2119 | low | CI fails, naming the entry, when a `.grype.yaml` / `.trivyignore` / `SECURITY.md` suppression passes its review date |

Phase 1 (Playwright specs first) does not apply: no user-facing behaviour changes. #2091 changes how existing
security specs are scheduled, and its validation is a CI run of the existing specs (section 3.3.2).

---

## 2. Research Findings (verified against the current tree, not the issue text)

### 2.1 #1506: flaky `TestResolveAllowedIP_Timeout`

- Test: `backend/internal/utils/url_testing_security_test.go:130-145`. It builds
  `context.WithTimeout(ctx, 1*time.Nanosecond)` and calls `resolveAllowedIP(ctx, "example.com", false)`.
- Code: `backend/internal/utils/url_testing.go:20-57`. `resolveAllowedIP` goes straight to
  `net.DefaultResolver.LookupIPAddr(ctx, host)` with **no up-front `ctx.Err()` check**.
- Root cause: the stdlib resolver runs the lookup in a singleflight goroutine and then `select`s between
  `ctx.Done()` and the result channel. When a fast resolver (CI runner cache) has already answered, both cases are
  ready and Go picks one at random, so the call sometimes returns IPs with a nil error. A 1 ns deadline is also not
  guaranteed to have expired at the moment `WithTimeout` checks it. The test is racy by construction.
- The second assertion (lines 141-144) only calls `t.Logf`, so a wrong error type can never fail the test.
- Same anti-pattern in `TestSSRFSafeDialer_ContextCancellation` (lines 200-215): `t.Logf` instead of a failure.
- `ssrfSafeDialer` (`url_testing.go:62-95`) duplicates the same "lookup, wrap `DNS resolution failed: %w`, reject
  empty" block as `resolveAllowedIP`, and has the same missing `ctx.Err()` check. That is the second occurrence, so
  CLAUDE.md's DRY rule applies.
- `contains` / `containsSubstring` helpers (lines 309-320) reimplement `strings.Contains`.
- `backend/internal/network/safeclient.go` has the same pattern a third time. A package-level seam
  `var lookupIPAddr = net.DefaultResolver.LookupIPAddr` (line 26) is called directly at line 602 (safe dialer) and
  line 661 (redirect check), with no `ctx.Err()` check. `utils` already imports `network` (`network.AddressPolicy`).
  The fix therefore belongs in `network`, as one exported helper that `utils` reuses (§3.1).
- `backend/internal/network/safeclient_test.go:874-884` has its own duplicate `contains` / `containsSubstr`
  helper, used at lines 569, 681 and 732 (among others).
- Other `time.Nanosecond` uses: `internal/crowdsec/console_enroll_test.go:315` sleeps 1 ms after creating the
  context, which is deterministic. `internal/security/url_validator_test.go:268-278` (`WithTimeout(1ns)`) asserts
  nothing (`_ = err`) and makes a real DNS call to `example.com`. It is the same anti-pattern as #1506, so it is
  fixed in commit 2.

### 2.2 #2112: toolchain image not reproducible (ROOT CAUSE FOUND)

I diffed the two published indexes from the issue directly in GHCR (`regctl`):

| | layer cache build `sha256:c16eaa2f…` | `--no-cache --pull` build `sha256:0112e111…` |
| --- | --- | --- |
| amd64 layers | `881fc932` **`b7357cfd`** `6c958b9f` `70102b8c` `c3337831` `4bf6d9e8` | `881fc932` **`708ee2ad`** `6c958b9f` `70102b8c` `c3337831` `4bf6d9e8` |
| arm64 layers | `b90627b8` **`f3ac3a82`** `63e379d2` `d61152da` `76a9eb90` `4bf6d9e8` | `b90627b8` **`936a906f`** `63e379d2` `d61152da` `76a9eb90` `4bf6d9e8` |

On both architectures **only layer 2** differs: the `toolchain-runtime` `apk add` layer. Both blobs are 66117 bytes
and their tar listings match exactly (all mtimes clamped to `2023-11-14 22:13:20`, which is `SOURCE_DATE_EPOCH`).
After extracting both, the only differing file is `var/log/apk.log`:

```text
< Running `apk add --no-cache --upgrade zlib=1.4-r0 musl>=1.2.6-r3 musl-utils>=1.2.6-r3` at 2026-12-01 12:05:54
> Running `apk add --no-cache --upgrade zlib=1.4-r0 musl>=1.2.6-r3 musl-utils>=1.2.6-r3` at 2026-12-01 12:07:47
```

- **Root cause:** apk-tools 3 writes a wall-clock timestamp into `/var/log/apk.log` on every `apk add`/`apk del`.
  `rewrite-timestamp=true` only clamps file *mtimes*, not file *contents*. So any two builds that execute that `RUN`
  differ, cached or not. The cache vs `--no-cache` framing in the issue was a coincidence: both runs missed the
  cache for that step.
- Ruled out by the same diff: the Go builds (caddy, crowdsec, cscli layers are byte-identical across cache and
  no-cache), `-trimpath`/`-buildvcs`, mtimes, and multi-arch index ordering (identical children apart from the apk
  layer).
- Verified locally against the pinned `alpine:3.25.0@sha256:6944…` (apk-tools 3.0.11): `apk add --no-cache
  --no-logfile zlib` exits 0 and leaves `/var/log` empty. Without `--no-logfile`, `/var/log/apk.log` is created.
- The current recipe has a second writer that did not exist on 2026-12-01: `.docker/scripts/strip-openssl.sh` runs
  `apk del --no-cache ssl_client apk-tools …` in its own `RUN`, which also appends a timestamped line.
- Expected, not a bug: `toolchain-runtime` uses `--upgrade` with `>=` floors for `musl`/`musl-utils`/`busybox`. A
  forced (`--no-cache --pull`) rebuild therefore picks up newer Alpine packages when Alpine publishes them, and the
  digest moves. That is the purpose of the security rebuild. After this fix the digest moves **only** when package
  content actually changes. The docs must say so.
- The concurrency race (#2110) is already fixed on `development`: `toolchain-image.yml:141-148` has the per-key
  `toolchain-publish-<key>` lock and the bump jobs re-resolve the tag. The comment at `toolchain-image.yml:290-291`
  and `docs/ci/toolchain-image.md:28-33` still describe #2112 as a known gap and must be updated.
- Side effect to expect: changing the `toolchain-runtime` stage body and `strip-openssl.sh` changes the
  `scripts/toolchain-key.sh` output.
  - **On the PR run** (the first push containing commit 3), `toolchain-image.yml` builds and publishes the new key.
    The `sync-pin-on-pr` job then pushes a pin commit onto the PR branch. The orchestrator must pull that commit
    before adding later commits.
  - **Pin-bot token fallback.** The pin push uses the `TOOLCHAIN_BOT_TOKEN` secret, a PAT, so the pushed commit
    re-triggers checks. If the secret is missing, the job falls back to `GITHUB_TOKEN` and warns
    (`toolchain-image.yml:487-490`). The commit is still pushed, but **checks do not re-trigger**. Someone must re-run
    `verify-toolchain-pin` (and any other required checks) by hand on the new head.
  - **On merge**, the push run on `development` finds `:<key>` already published by the PR run. The plan step sets
    `should_build=false` (`toolchain-image.yml:244-251`) and reuses the digest, so merging does not rebuild.
- Existing behaviour, not introduced by this plan: the build step (`toolchain-image.yml:271-278`) adds
  `${TOOLCHAIN_IMAGE}:latest` whenever `SAME_REPO == true`, and that includes **same-repo PR builds**. Once commit 3's
  PR run builds, `:latest` briefly points at the unmerged recipe until the next `development`/`main` build.
  Consumers pin by digest, so nothing breaks. But `:latest` is not a trustworthy "merged recipe" pointer. This plan
  does not change it; it is follow-up F6 (§7).

### 2.3 #2091: security shard imbalance

`bash scripts/ci/shard-security-specs.sh --report` today:

```text
shard 1: 30 specs, weight 424   (CHAIN_ENFORCEMENT 135 + CHAIN_SECURITY 289)
shard 2: 18 specs, weight 150
shard 3: 17 specs, weight 152
```

Shard 1 also runs `tests/integration/multi-feature-workflows.spec.ts` (14 tests) before the security project
(`e2e-tests-split.yml:489-497`, and the equivalent firefox/webkit blocks). Total security weight is 726, so the ideal
load is about 242 per shard.

- `CHAIN_ENFORCEMENT` (8 specs) is a real ordered dependency chain (emergency reset, whitelist blocking, security
  UI, break-glass recovery). It must stay pinned.
- `CHAIN_SECURITY` (22 specs) is, in the script's own words, "a static over-approximation". It pins every
  `tests/security/` spec that calls the backend without setting its own admin whitelist.
- In a fresh shard container, `security-shard.setup.ts` runs `/emergency/security-reset`, so Cerberus starts
  **disabled**. A spec that only "needs the bypass" because Cerberus is ON does not need it in a fresh container
  where Cerberus is OFF. Many `CHAIN_SECURITY` specs are therefore likely to pass on shards 2 and 3.
- Ordering trap: within a shard, Playwright runs files in path order. `tests/security-enforcement/…` sorts before
  `tests/security/…` (`-` is 0x2D, `/` is 0x2F). So an unpinned `tests/security/` spec on shard 2 or 3 runs **after**
  that shard's balanced enforcement specs, not in a pristine container. Passing alone in a fresh container is
  necessary but not sufficient. The final proof is a CI run of the real shard lists.
- Security E2E jobs are skipped on `pull_request` events (`e2e-tests-split.yml:313`:
  `github.event_name != 'pull_request'`). PR CI therefore does **not** exercise this change. Validation needs a
  `workflow_dispatch` of `E2E Tests` on the branch.
- `scripts/ci/shard-security-specs.test.sh` (134-line self-test) is **not run by any workflow**. Wire it into
  `quality-checks.yml` in this PR.
- The `--generate` balancer seeds shard 1 with only the pinned weight. It does not count the multi-feature pre-step.

### 2.4 #1483: Go workspace coverage per scanner

`go.work` uses `./agent`, `./backend`, `./plugins/powerdns`. Only `backend/` (and `frontend/`) are first-class in
most local tooling. Verified coverage matrix (before this PR):

| Scanner | Where | backend | agent | plugins/powerdns |
| --- | --- | --- | --- | --- |
| CodeQL Go | CI `codeql.yml` (repo-root autobuild via `go.work`) | yes | yes | yes |
| CodeQL Go | local `scripts/pre-commit-hooks/codeql-go-scan.sh` (`--source-root=backend`) | yes | **no** | **no** |
| CodeQL Go | skill `.claude/skills/security-scan-codeql-scripts/run.sh:202` (`backend`) | yes | **no** | **no** |
| golangci-lint full (incl. gosec) | CI `quality-checks.yml` backend-quality / agent-quality | yes | yes | **no** |
| golangci-lint full | `make lint-backend` / `make lint-agent` | yes | yes | **no** |
| golangci-lint fast | pre-commit `golangci-lint-fast.sh` (`for module in backend agent`) | yes | yes | **no** |
| go vet | pre-commit `go-vet` / `go-vet-agent` | yes | yes | **no** |
| Semgrep | pre-commit (staged files, any path) | yes | yes | yes |
| Semgrep | CI full scan `semgrep-scan.sh` default `TARGETS=(Dockerfile backend frontend/src scripts .github/workflows)` | yes | **no** | **no** |
| govulncheck | local `scripts/security-scan.sh` (`cd backend`); not run in any workflow | yes | **no** | **no** |
| GORM scanner | `scripts/scan-gorm-security.sh` `SCAN_DIR=backend` | yes | N/A, no `gorm.io` in `agent/go.mod` | N/A, no `gorm.io` in plugin `go.mod` |
| Trivy image / Grype SBOM | CI on shipped images | shipped | agent image (orthrus) | N/A: plugin is not in the image (Dockerfile only creates an empty `/app/plugins`) |
| Trivy fs | skill `security-scan-trivy` (repo root) | yes | yes | yes |
| Plugin build + tests | CI `quality-checks.yml:509-516` (`make plugin-powerdns`, `-smoke`) | n/a | n/a | yes |

Notes:

- `scripts/security/codeql-findings-gate.sh:24-37` documents why local scans use `--source-root=backend`: a
  repo-root scan picks up untracked directories such as `.claude/worktrees/**`, which exist on the dev host right
  now and are git-ignored (`.gitignore:349`). The gate then prefixes Go result paths with `backend/` (line 74-78) to
  match CI's repo-root-relative paths. A plain switch to `--source-root=.` would be wrong twice: it would scan
  worktree junk, and it would rewrite `agent/…` paths to `backend/agent/…`.
- CodeQL autobuild in the plugin module writes `plugins/powerdns/go.sum`, which is already git-ignored
  (`.gitignore:357`). Scanning a staged copy keeps it out of the working tree entirely.
- `plugins/powerdns` builds in workspace mode with `backend`'s `go.sum`, so golangci-lint run from
  `plugins/powerdns` resolves without a committed plugin `go.sum`.

### 2.5 #2119: suppression review dates nobody checks

Re-verified 2026-12-05. The past-due entries the issue lists (as of 2026-12-01) were already cleaned up on
2026-12-04 (Alpine 3.25 bump, go-jose re-add, PR #2166). Today:

- `.grype.yaml`: 8 `ignore` entries (CVE-2026-119586 appears twice, for `sqlite` and `sqlite-libs`). Every one has
  `expiry: "2027-01-01"`. Block comments also contain free-text dates (`Review: 2026-12-04 — …`, `Re-added
  2026-12-04`). The checker reads only the structured `expiry` field, never comments.
- `.trivyignore`: 7 vulnerability IDs in 4 comment blocks. Every block has `# exp: 2027-01-01` and a
  `# Review by: 2027-01-01 …` line. Some `Review by:` lines carry a **second, bracketed date**, for example
  `# Review by: 2027-01-01 (re-verified still present 2026-12-02)` and
  `# Review by: 2027-01-01 (re-verified still present 2026-12-04; CVE-… fixed upstream …)`. A parser that takes the
  earliest date on the line would wrongly read 2026-12-02 and fail today. Dates must be taken only from the token
  directly after the label (§3.5). There are also 3 non-vulnerability path entries (`.cache/`, `playwright/.auth/`,
  `backend/internal/api/routes/keys/hecate-ca.key`), which carry no dates and must be classified as paths.
- `SECURITY.md` "Known Vulnerabilities": 3 level-3 entries. Two use `Review 2027-01-01;` (capitalised). The BusyBox
  entry uses lowercase `review 2027-01-01,` (`SECURITY.md:158`). The same bodies also contain other dates that are
  not review dates: `- Reported: 2026-12-04` (line 135), `- Discovered: 2026-12-04` (line 145), and
  `(2026-12-04 correction: …)`. Above the first entry is `Last reviewed: 2026-12-04` (line 63), which must not be
  read as an entry date.
- `audit-ci.json` and `frontend/audit-ci.json`: empty allowlists, and the format has no date field.
- Grype has no native expiry field (the issue confirms this). `expiry:` is documentation only.
- So the "review past-due entries" half of #2119 is **already done**. The remaining work is the checker. Without
  it, every entry lapses again on 2027-01-01 with no signal. This PR does not add, extend or edit any suppression
  entry, so CLAUDE.md's Suppression Hygiene re-scan is **not triggered**. If the implementer does touch an entry,
  the full hygiene audit applies (section 3.5).

---

## 3. Technical Specifications

### 3.1 #1506: deterministic context handling in DNS resolution

**Shared seam: `backend/internal/network/safeclient.go`.** `network` already owns the test seam `lookupIPAddr` and
`utils` already imports `network`, so the single helper lives there:

```go
// LookupHostIPs resolves host through the package lookup seam. It returns a
// wrapped ctx.Err() without starting a lookup when ctx is already done, so a
// dead context can never race a fast resolver and "succeed". The returned
// error wraps the context error (errors.Is works). It does not reject empty
// results; callers keep their own empty-result and policy handling.
func LookupHostIPs(ctx context.Context, host string) ([]net.IPAddr, error)
```

Behaviour:

1. `if err := ctx.Err(); err != nil { return nil, fmt.Errorf("DNS resolution aborted: %w", err) }`
2. `return lookupIPAddr(ctx, host)`. The seam is unchanged, so `safeclient_policy_test.go`'s seam swap keeps
   working.

Call sites switched to `LookupHostIPs`, each keeping its current wrapping text so existing message assertions still
match:

| File:line | Caller | Wrapping kept |
| --- | --- | --- |
| `network/safeclient.go:602` | safe dialer | `DNS resolution failed for %s: %w` |
| `network/safeclient.go:661` | redirect check | `DNS resolution failed for redirect target %s: %w` |
| `utils/url_testing.go:35` | `resolveAllowedIP` (hostname path only; the IP-literal fast path needs no context) | `DNS resolution failed: %w` |
| `utils/url_testing.go:73` | `ssrfSafeDialer` | `DNS resolution failed: %w` |

Messages stay `"DNS resolution failed…"` only when the lookup itself errors. The aborted case wraps as
`DNS resolution failed: DNS resolution aborted: context canceled`, which still satisfies
`errors.Is(err, context.Canceled)` and the existing substring checks.

`utils`: delete the now-redundant lookup code in both functions. `utils` behaviour is otherwise unchanged. The only
new export is `network.LookupHostIPs`.

Not changed: `internal/security/url_validator.go:321-324`. It uses `(&net.Resolver{}).LookupIP` with a fresh
`context.Background()`-derived timeout, so it never receives a dead caller context. A different resolver API
(`LookupIP`, `"ip"` network) would widen the commit, so it stays as is.

**`backend/internal/network/safeclient_test.go` and a new `network/lookup_test.go`**

- Delete `contains` / `containsSubstr` (lines 874-884); replace every call site with `strings.Contains`.
- New `TestLookupHostIPs_ContextAlreadyDone`, table-driven over a canceled context and a past-deadline context.
  Swap the seam to a stub that calls `t.Fatal` if invoked, proving the lookup never starts. Assert
  `errors.Is(err, context.Canceled)` and `errors.Is(err, context.DeadlineExceeded)` respectively. No `t.Parallel()`,
  because the seam is process-wide (as the seam comment requires).
- New `TestLookupHostIPs_LiveContextUsesSeam`: the stub returns a fixed address, and the result is passed through.

**`backend/internal/utils/url_testing_security_test.go`**

| Test | Change |
| --- | --- |
| `TestResolveAllowedIP_Timeout` | Rename to `TestResolveAllowedIP_ContextAlreadyDone`, table-driven: (a) `context.WithCancel` then `cancel()` before the call gives `errors.Is(err, context.Canceled)`; (b) `context.WithDeadline(ctx, time.Now().Add(-time.Second))` gives `errors.Is(err, context.DeadlineExceeded)`. Both use `t.Fatalf` on mismatch. No network is touched because the check fires first. |
| new `TestResolveAllowedIP_IPLiteralIgnoresContext` | A canceled context plus the public literal `"8.8.8.8"` still returns the IP. This pins the fast-path contract. |
| `TestSSRFSafeDialer_ContextCancellation` | Replace the `t.Logf` fallback with `if !errors.Is(err, context.Canceled) { t.Fatalf(...) }`. |
| `contains` / `containsSubstring` | Delete; replace call sites with `strings.Contains`. |

Validation (commit 1):
`cd backend && go test ./internal/utils/ ./internal/network/ -run 'ResolveAllowedIP|SSRFSafeDialer|LookupHostIPs' -count=50 -race`
must be 50/50 green. Then `go test ./internal/utils/... ./internal/network/...`.

**Commit 2: `backend/internal/security/url_validator_test.go:268-278`** (`TestValidateExternalURL_Options/WithTimeout`)

Replace the non-asserting `ValidateExternalURL("https://example.com", WithTimeout(1*time.Nanosecond))` call. It
discards `err` and makes a real DNS call. Assert the option deterministically instead: apply `WithTimeout(5 *
time.Second)` to a zero `ValidationConfig` and assert `cfg.Timeout == 5*time.Second`. Keep the sibling "Multiple
options" subtest as is (localhost, no DNS). No production change. Validation:
`go test ./internal/security/ -run TestValidateExternalURL_Options -count=20 -race`.

### 3.2 #2112: toolchain image determinism

#### 3.2.1 Fix (commit 3)

| File | Change |
| --- | --- |
| `Dockerfile` `toolchain-runtime` (line ~990) | `RUN apk add --no-cache --no-logfile --upgrade "zlib=…" "musl>=…" "musl-utils>=…" "busybox>=…"` |
| `.docker/scripts/strip-openssl.sh` | `apk del --no-cache --no-logfile ssl_client apk-tools libapk libssl3 libcrypto3`; then a guard: `[ ! -e /var/log/apk.log ] \|\| { echo "ERROR: /var/log/apk.log present (non-reproducible)"; exit 1; }`. Update the header comment to explain why. |
| `Dockerfile` final runtime stage (lines ~1054-1057) | Add `--no-logfile` to both `apk add` calls for consistency. The app image is not required to be reproducible, but the shared script's guard runs in that stage too, so it must not find a log left by an earlier `apk add`. |
| `.github/workflows/toolchain-image.yml:283-291` | Replace the "Known gap … (#2112)" comment with the root cause (`apk.log` content) and the `--no-logfile` rule. |
| `docs/ci/toolchain-image.md` "Determinism" | Remove the known-gap paragraph. Explain: the digest is a function of the key **plus** the Alpine package set the floors resolve to. A forced rebuild legitimately moves the digest when Alpine ships newer `musl`/`busybox`/… builds, and only then. Mention the canary (3.2.2). |

Constraint for every future `apk` call in `toolchain-runtime` or `strip-openssl.sh`: it must pass `--no-logfile`.
The guard in `strip-openssl.sh` and the canary enforce this.

Expected key churn: `scripts/toolchain-key.sh` hashes the `toolchain-runtime` body and `strip-openssl.sh`, so the
key changes. No `SCHEMA_VERSION` bump is needed.

#### 3.2.2 Canary (commit 4)

New script **`scripts/ci/toolchain-determinism-canary.sh`**

```text
Usage: toolchain-determinism-canary.sh <oci-tar-a> <oci-tar-b>
Exit:  0 identical index digest; 1 digests differ (with a diagnosis); 2 usage/tooling error
```

- Extracts `index.json` from each OCI-layout tarball (`tar -xOf … index.json`), takes the top-level manifest
  digest, and compares them.
- On mismatch it prints, per platform child: the layer digest lists side by side, and for each differing layer
  index, the per-file `sha256sum` diff of the two layer tarballs. This is the same diagnosis that found the `apk.log`
  cause. Output uses `::error title=Toolchain determinism::…` with the differing file paths named.
- Dependencies: `bash`, `tar`, `jq`, `sha256sum`, `gzip`. No registry access.

New bats test **`scripts/tests/toolchain-determinism-canary.bats`**. It builds tiny synthetic OCI layouts in
`$BATS_TEST_TMPDIR` (one platform, two layers, using `tar`, `gzip`, `jq` and computed digests). Cases:

1. identical layouts exit 0;
2. one layer file content differs: exit 1, and the output names the file path (for example `var/log/apk.log`);
3. a missing tar argument exits 2;
4. a tarball without `index.json` exits 2.

New step in **`.github/workflows/toolchain-image.yml`** `build-toolchain` job, right after
"Build toolchain image", with `if: steps.plan.outputs.should_build == 'true'`. It runs for same-repo and fork builds
alike because it never pushes.

```yaml
- name: Determinism canary (rebuild runtime stage twice, compare digests)
  env:
    KEY: ${{ needs.toolchain-key.outputs.key }}
  run: |
    set -euo pipefail
    for run in a b; do
      docker buildx build \
        --target toolchain-runtime \
        --platform linux/amd64,linux/arm64 \
        --provenance=false --sbom=false \
        --no-cache-filter toolchain-runtime \
        --cache-from type=gha,scope=toolchain \
        --build-arg "CHARON_TOOLCHAIN_TAG=${KEY}" \
        --output "type=oci,dest=${RUNNER_TEMP}/canary-${run}.tar,rewrite-timestamp=true" \
        .
      sleep 2   # guarantee the two runs straddle a wall-clock second
    done
    bash scripts/ci/toolchain-determinism-canary.sh "${RUNNER_TEMP}/canary-a.tar" "${RUNNER_TEMP}/canary-b.tar"
```

Design notes:

- `--no-cache-filter toolchain-runtime` forces the `apk` and `strip` `RUN`s (the nondeterministic class) to run
  again in both canary builds. The Go compile stages come from the cache the main build just wrote, so the canary
  costs about 1 to 2 minutes, not a full rebuild.
- The canary compares two local OCI exports, not the pushed digest. Registry and OCI exporters may differ in index
  annotations, and a self-consistent pair is the property we need.
- No `${{ }}` in `run:` (all through `env:`), as the workflow already does.
- Add `scripts/ci/toolchain-determinism-canary.sh` to the `toolchain-key-tests` job in `quality-checks.yml`
  (shellcheck list plus `bats scripts/tests/toolchain-determinism-canary.bats`).

Out of scope: a full `--no-cache` double build that also proves Go compile determinism. The 2026-12-01 diff already
shows the compile layers are reproducible. This is a follow-up issue (section 7).

### 3.3 #2091: security shard rebalancing (cheaper fix; fixture work deferred)

Scope decision: do the cheaper fix from the issue (empirically unpin, regenerate with `--generate 3`) and make the
generator aware of the shard-1 pre-step. Do **not** build the per-spec admin-whitelist fixture in this PR. It touches
up to 22 spec files and their setup semantics, which is a test refactor, not a CI fix. Any spec that still has to
stay pinned after triage becomes the scope of a follow-up issue (section 7).

#### 3.3.1 Script changes (commit 5, no assignment change yet)

`scripts/ci/shard-security-specs.sh`:

- New constant `SHARD1_PRESTEP_SPECS=(tests/integration/multi-feature-workflows.spec.ts)`. Comment it: these run on
  shard 1 before the security project, in the same container (see `e2e-tests-split.yml`).
- `generate`: seed `load[1]` with the summed `weight_of` of `SHARD1_PRESTEP_SPECS` before placing balanced specs.
  Fail if a pre-step file is missing.
- `report`: print one extra line, `shard 1 pre-step: +<w> (tests/integration/multi-feature-workflows.spec.ts)`, and
  include the pre-step in shard 1's printed total as `weight <security> (+<pre> pre-step)`. Keep the line format
  greppable.
- Keep `CHAIN_ENFORCEMENT` and the `pinned` validation unchanged.

`scripts/ci/shard-security-specs.test.sh`: add cases for (a) the generator seeding shard 1 with the pre-step weight
(fixture tree with a fake pre-step spec), (b) `--report` printing the pre-step line, and (c) a missing pre-step file
failing `--generate`.

`.github/workflows/quality-checks.yml`: new step or job `security-shard-script-tests` that runs
`shellcheck --severity=error scripts/ci/shard-security-specs.sh scripts/ci/shard-security-specs.test.sh` and
`bash scripts/ci/shard-security-specs.test.sh`. Today the self-test never runs in CI.

#### 3.3.2 Empirical triage and rebalance (commit 6)

Procedure. The implementer is `playwright-dev` (triage) with `devops` (script/manifest). All commands run in the
foreground.

1. **Fresh-container triage (local, necessary condition).** For each of the 22 `CHAIN_SECURITY` specs:
   recreate the E2E stack with a fresh volume (`.claude/skills/scripts/skill-runner.sh docker-rebuild-e2e` once,
   then a `docker compose … down -v && up -d` per spec), then
   `npx playwright test <spec> --project=security-tests`. Record pass or fail in a scratch table (not committed).
   Locally `security-tests` uses Firefox. A run that reports zero tests is a failure.
2. Move every passing spec out of `CHAIN_SECURITY`. If none remain, delete the array and its comment, and change
   `generate` to pin only `CHAIN_ENFORCEMENT`. Otherwise keep the residual list with a one-line reason per spec
   (`fails without bypass: <symptom>`).
3. Regenerate: `bash scripts/ci/shard-security-specs.sh --generate 3 > scripts/ci/security-shard-manifest.txt`.
   Check with `--report`. Target: the heaviest shard, pre-step included, is at most 1.3 times the lightest.
   With `CHAIN_SECURITY` empty the expected split is about 149 / 288 / 289 before rebalancing and about 255 / 243 /
   242 after, so the target is reachable.
4. **CI confirmation (sufficient condition, orchestrator runs it).** Push the branch, then run
   `gh workflow run e2e-tests-split.yml --ref fix/ci-reliability-bundle -f test_category=security -f browser=all`.
   This is CI, so the full cross-browser run is allowed. PR events skip these jobs. All 9 security jobs must pass.
   If an unpinned spec fails in its new shard (for example it runs after a balanced enforcement spec that leaves
   state behind), re-pin only that spec, regenerate, and re-dispatch. At most 2 iterations; then stop and report.
5. Record before and after shard durations from the dispatch run in the PR description.

Update the comment blocks in `e2e-tests-split.yml` (lines ~299-305, and the shard-1 notes at ~468-497 plus the
firefox/webkit copies) and the manifest header so they no longer say the bypass-dependent `tests/security` specs are
pinned (or so they list the residual ones).

### 3.4 #1483: every Go workspace module, every scanner

#### 3.4.1 Shared module list (DRY)

New **`scripts/lib/go-work-modules.sh`**, sourced, not executed:

```bash
# go_work_modules [root] -> prints the go.work `use` directories (no leading ./), one per line, sorted.
go_work_modules()
```

It is implemented with `go work edit -json "$root/go.work" | jq -r '.Use[].DiskPath | ltrimstr("./")' | sort`. If
`go` is unavailable it falls back to an `awk` parse of the `use ( … )` block, because some CI jobs (Semgrep
container) have no Go toolchain. Bats test `scripts/tests/go-work-modules.bats` covers block form, single-line
`use ./x` form, and the fallback parser with `PATH` stripped of `go`.

#### 3.4.2 Local CodeQL Go scan on the whole workspace (commit 7)

`scripts/pre-commit-hooks/codeql-go-scan.sh`:

1. **Stage a clean source copy of the Go workspace only.** Include tracked files plus untracked-not-ignored files
   (so uncommitted edits are scanned), limited to `go.work`, `go.work.sum` and the `go.work` module directories. This
   excludes ignored paths (`.claude/worktrees/**`, build output, the plugin `go.sum`) and avoids copying
   `frontend/node_modules`-scale trees. `git ls-files` runs against the repo root explicitly (`git -C "$ROOT"`,
   where `ROOT` is `git rev-parse --show-toplevel`), so the script works from any working directory:

   ```bash
   ROOT="$(git rev-parse --show-toplevel)"
   STAGE="$(mktemp -d)"; trap 'rm -rf "$STAGE"' EXIT
   mapfile -t MODULES < <(go_work_modules "$ROOT")
   git -C "$ROOT" ls-files -z --cached --others --exclude-standard -- go.work go.work.sum "${MODULES[@]}" \
     | (cd "$ROOT" && while IFS= read -r -d '' f; do [ -e "$f" ] && printf '%s\0' "$f"; done) \
     | tar -C "$ROOT" --null -T - -cf - | tar -xf - -C "$STAGE"
   ```

   The existence filter drops tracked-but-deleted files. `.github/codeql/` is not staged; config and extension packs
   are passed by absolute `$ROOT` path (steps 2-3). Go files outside `go.work` modules (for example
   `scripts/ci/check_muzzle_allowlist_parity.go`, run via `go run`) are not built by autobuild in CI either, so the
   extraction-parity baseline is unaffected. `git worktree` is **not** an option: CLAUDE.md forbids worktrees, and
   this copy needs no git metadata.
2. `codeql database create "$ROOT/codeql-db-go" --language=go --source-root="$STAGE"`, with
   `--codescanning-config` given as an absolute repo path, as in CI. Autobuild picks up `go.work`.
3. Analyse with the absolute `--additional-packs="$ROOT/.github/codeql/extensions"`. The output stays
   `$ROOT/codeql-results-go.sarif`.
4. Extraction-parity baseline: sum `GoFiles + CgoFiles` over **every** module from `go_work_modules`
   (`(cd "$STAGE/$m" && go list -json ./...)`). Keep the existing drift error message.
5. SARIF paths are now repo-root-relative (`backend/…`, `agent/…`, `plugins/powerdns/…`), the same as CI.

`scripts/security/codeql-findings-gate.sh`: for Go, normalise only paths that are **not** already under a
`go.work` module directory. Prepend `backend/` only to legacy module-relative paths, so case 8 and old SARIF still
work. Source the module list from `scripts/lib/go-work-modules.sh`. Update the header comment (lines 24-41).
`scripts/security/tests/codeql-findings-gate.bats`: add case 9, a Go SARIF result at `plugins/powerdns/main.go` that
must **not** be rewritten to `backend/plugins/…` and must match a fixture suppression keyed by the repo-root path.
Add `scripts/security/testdata/case9-*.{sarif,yml}`.

`.claude/skills/security-scan-codeql-scripts/run.sh:202`: the Go branch delegates to
`scripts/pre-commit-hooks/codeql-go-scan.sh` instead of its own `--source-root=backend` scan (DRY). The implementer
must check that the skill's downstream result handling still finds `codeql-results-go.sarif`.

`scripts/ci/check-codeql-parity.sh`: new assertions so this cannot drift back. The Go pre-commit script must
contain `go-work-modules.sh` and `--exclude-standard`, and must **not** contain `--source-root=backend`.

`.github/codeql/codeql-config.yml` needs no change. CI already scans the repo root.

#### 3.4.3 Lint, vet, Semgrep, govulncheck, plus a coverage guard (commits 8 and 9)

The work is split in two (supervisor S1). Any pre-existing findings are surfaced and fixed first, as a reviewable
unit, before CI starts enforcing on them.

- **Commit 8 (`backend-dev`, local tooling plus fixes):** the local-tool rows below (`golangci-lint-fast.sh`,
  `lefthook.yml`, `Makefile` `lint-plugins`, `semgrep-scan.sh` targets, `security-scan.sh`, GORM header). Then run
  `make lint-agent lint-plugins`, `bash scripts/pre-commit-hooks/semgrep-scan.sh` and `bash scripts/security-scan.sh`
  in the foreground, and fix every finding in `agent/` and `plugins/powerdns/` in the same commit. The Semgrep target
  change is in this commit, so CI's Semgrep job enforces it on the next push. That is why the findings must be fixed
  here.
- **Commit 9 (`devops`, CI wiring plus guard):** the `quality-checks.yml` golangci-lint step for `plugins/powerdns`,
  plus `check-scanner-module-coverage.sh`, its bats test, and its CI and lefthook wiring.

| File | Change |
| --- | --- |
| `scripts/pre-commit-hooks/golangci-lint-fast.sh` | Replace `for module in backend agent` with the module list from `go_work_modules`. Each module still uses `--config "$ROOT_DIR/.golangci-fast.yml"`. The `git add -u -- "$module/*.go"` re-stage line works unchanged for `plugins/powerdns`. |
| `lefthook.yml` | Add `go-vet-plugins` (`glob: "plugins/**/*.go"`, `run: cd plugins/powerdns && go vet ./...`). Extend the `golangci-lint-fast` glob comment if needed. |
| `Makefile` | New target `lint-plugins` with the same docker invocation as `lint-agent`, `-w /app/plugins/powerdns`, `--config ../../backend/.golangci.yml`. Add it to `.PHONY` and `help`. |
| `.github/workflows/quality-checks.yml` | Step in `backend-quality` after "Build and test PowerDNS plugin": `Run golangci-lint (plugins/powerdns, full config)`, using the same pinned `step-security/golangci-lint-action` and version as the backend/agent steps, `working-directory: plugins/powerdns`, `args: --config ../../backend/.golangci.yml --timeout=10m`. |
| `scripts/pre-commit-hooks/semgrep-scan.sh` | Default `TARGETS` adds `agent` and `plugins`: `(Dockerfile backend agent plugins frontend/src scripts .github/workflows)`. `agent/Dockerfile` is covered through `agent`. |
| `scripts/security-scan.sh` | Run `govulncheck ./...` in every `go_work_modules` module. Aggregate the results and fail if any module has a HIGH/CRITICAL hit, keeping the current semantics. The outdated-package check stays backend-only and is documented as such. |
| `scripts/scan-gorm-security.sh` | No scan change. Document in its header that GORM lives only in `backend` (guarded below). |

New guard **`scripts/ci/check-scanner-module-coverage.sh`**, with grep and structural assertions in the style of
`check-semgrep-parity.sh`. For every module `m` from `go_work_modules`:

1. `quality-checks.yml` contains a golangci-lint step with `working-directory: $m`.
2. `Makefile` has a `lint-*` target that runs in `/app/$m`.
3. `semgrep-scan.sh` default `TARGETS` contains `$m` or its top-level directory.
4. `golangci-lint-fast.sh` and `codeql-go-scan.sh` source `go-work-modules.sh` (structural, once).
5. GORM guard: no module other than `backend` lists `gorm.io/` in its `go.mod`. If one does, fail with
   "extend scripts/scan-gorm-security.sh SCAN_DIR".

Failure format: `::error title=Scanner module coverage::<scanner> does not cover <module>`. Bats test
`scripts/tests/check-scanner-module-coverage.bats` uses fixture repos (a passing tree, a missing lint step, a missing
Semgrep target, a GORM import in a non-backend module). Wire it into `quality-checks.yml` next to
`codecov-trigger-parity-guard` (shellcheck plus run plus bats), and into lefthook `pre-commit` with
`glob: "{go.work,Makefile,lefthook.yml,.github/workflows/quality-checks.yml,scripts/pre-commit-hooks/*.sh}"`.

Gate risk: the first full golangci-lint (gosec) and Semgrep runs over `plugins/powerdns` and `agent` may report
existing findings. These block CI, so they are **fixed in commit 8** per the Definition of Done, not filed. If a
Semgrep or gosec finding is security-relevant, **stop and report to the orchestrator** before fixing. It may need a
private advisory and a separate `(security)` fix per CLAUDE.md.

CLAUDE.md update (orchestrator step, not a dev-agent task; supervisor S2): after commit 8 lands, the main session
adds `make lint-plugins` to CLAUDE.md Definition of Done step 5, next to `make lint-agent`, e.g. "(and
`make lint-agent` if `agent/` changed, `make lint-plugins` if `plugins/` changed)". Only the main session edits
CLAUDE.md. It is committed as part of commit 9 or as a separate `docs:` commit in this PR, at the orchestrator's
choice.

### 3.5 #2119: suppression expiry check (commit 10)

New **`scripts/ci/check-suppression-expiry.sh`**

```text
Usage: check-suppression-expiry.sh [--root <dir>]
Env:   TODAY=YYYY-MM-DD   (override for tests; default: date -u +%F)
       WARN_DAYS=N        (default 14; ::warning for entries due within N days)
Exit:  0 all entries current; 1 at least one entry past due or undated; 2 usage/parse error
```

| Source | Parse rule | Entry name in messages |
| --- | --- | --- |
| `.grype.yaml` | `yq -o=json '.ignore'` (mikefarah/kislyuk dual syntax, like `codeql-findings-gate.sh:118-136`). Read only the structured `expiry` field; comments are never parsed. Every entry **must** have `expiry`; missing means fail ("undated"). | `.grype.yaml: <vulnerability> [<package.name>]` |
| `.trivyignore` | Line-classified block parse (rules below). | `.trivyignore:<line>: <ID>` |
| `SECURITY.md` | Section parse (rules below). | `SECURITY.md: <heading text>` |

**`.trivyignore` rules** (B1):

- A block is a run of `#` comment lines followed by one or more entry lines. A blank line or a new comment run
  after entry lines starts a new block.
- **Date extraction is label-anchored.** Only these two regexes yield dates, and only the **first** date directly
  after the label is captured:
  `^#[[:space:]]*exp:[[:space:]]*([0-9]{4}-[0-9]{2}-[0-9]{2})` and
  `^#[[:space:]]*[Rr]eview by:[[:space:]]*([0-9]{4}-[0-9]{2}-[0-9]{2})`.
  Any other date on the line (such as `(re-verified still present 2026-12-02)`) and dates on other comment lines are
  ignored. If both labels appear, the block's due date is the earlier of the two **captured** dates.
- Every non-comment, non-blank line is classified strictly:
  - **Path entry** if it contains `/` (for example `.cache/`, `backend/…/hecate-ca.key`). No date required.
  - **Vulnerability entry** if it matches
    `^(CVE-[0-9]{4}-[0-9]{4,}|GHSA(-[0-9a-z]{4}){3}|GO-[0-9]{4}-[0-9]{4,}|AVD-[A-Z]+-[0-9]+)$`. The block must
    yield a date, otherwise fail ("undated").
  - **Anything else:** exit 2 with `unrecognized .trivyignore entry at line N: <text>`, so a new ID form is never
    silently skipped.

**`SECURITY.md` rules** (B1):

- Scope: from the `## Known Vulnerabilities` line to the next level-2 heading. The section preamble before the first
  `^###` heading (which holds `Last reviewed: 2026-12-04`) is **not** an entry and is never parsed for dates.
- Each `^###` heading starts an entry, whose body runs to the next `^###` or the section end.
- Review date: the first case-insensitive match in the body of
  `\breview([[:space:]]+by)?:?[[:space:]]+([0-9]{4}-[0-9]{2}-[0-9]{2})`. With `grep -oiE`/`awk` this matches
  `Review 2027-01-01;`, `review 2027-01-01,` and `Review by: 2027-01-01`. It does **not** match
  `Last reviewed: …` (the word boundary plus the following whitespace exclude `reviewed`). It also does not match
  `- Reported: 2026-12-04`, `- Discovered: 2026-12-04` or `(2026-12-04 correction: …)`, because only a date
  directly after the `review` label counts.
- An entry with no match fails ("undated").

- Past due means `date < TODAY`. A past-due entry prints
  `::error title=Suppression review overdue::<entry> review date <date> has passed; re-verify per CLAUDE.md "Vulnerability Suppression Hygiene" and re-date or remove it`.
- Due within `WARN_DAYS` prints `::warning title=Suppression review due soon::…`.
- Dates are compared as ISO strings after a strict `^[0-9]{4}-[0-9]{2}-[0-9]{2}$` check. A malformed date exits 2
  with the entry named.
- `audit-ci.json` files: no date field exists. The script only notes when an allowlist is non-empty
  (`::notice`), and does not fail.

Bats test **`scripts/tests/check-suppression-expiry.bats`**, with fixture roots under `$BATS_TEST_TMPDIR`:

1. all current: exit 0;
2. grype past due: exit 1, names the vulnerability and package;
3. grype entry without `expiry`: exit 1, "undated";
4. grype comment containing an old free-text date while `expiry` is current: exit 0 (comments are not parsed);
5. trivy block with `exp:` past due: exit 1, names line and ID;
6. trivy block where the `Review by:` captured date is earlier than `exp:`: the earlier captured date wins;
7. **trivy `Review by: 2027-01-01 (re-verified still present 2026-12-02)` with `TODAY=2026-12-05`: exit 0**. The
   bracketed date is ignored. This is the regression case for B1;
8. trivy `Review by:` with a bracketed **later** date (`2026-11-01 (next check 2027-06-01)`, `TODAY=2026-12-05`):
   exit 1, because the label-anchored date is due;
9. trivy path entry without a date: classified as a path, exit 0;
10. trivy unrecognized entry line (for example `FOO-123`): exit 2, names the line;
11. trivy `AVD-DS-0001` entry without a date: exit 1, "undated";
12. SECURITY.md entry with lowercase `review 2027-01-01,`: exit 0 and parses 2027-01-01;
13. SECURITY.md entry with `Review by: 2026-11-01` past due: exit 1, names the heading;
14. **SECURITY.md entry whose body has `- Reported: 2026-01-01` and `- Discovered: 2026-01-01` and
    `review 2027-01-01`, with `TODAY=2026-12-05`: exit 0**. Reported/Discovered are never taken as review dates;
15. SECURITY.md entry with only `Reported:` / `Discovered:` dates and no review date: exit 1, "undated";
16. SECURITY.md preamble `Last reviewed: 2020-01-01` above entries that are all current: exit 0;
17. warning window: exit 0 plus `::warning`;
18. malformed date: exit 2;
19. the `TODAY` override is respected;
20. **live tree**: the real repo passes with `TODAY=2026-12-05` and fails, naming all 8 grype entries, 7 trivy IDs
    and 3 SECURITY.md headings, with `TODAY=2027-01-02`.

Wiring:

- `quality-checks.yml`: new job `suppression-expiry-guard` (harden-runner, checkout, install bats, shellcheck, then
  `bash scripts/ci/check-suppression-expiry.sh`, then bats). Runs on every PR.
- `repo-health.yml` (daily cron plus dispatch): step `Check vulnerability suppression review dates` running the
  script. This catches dates that lapse with no PR open.
- lefthook `pre-commit`: `suppression-expiry` with `glob: "{.grype.yaml,.trivyignore,SECURITY.md}"`.

Suppression Hygiene: this commit must **not** modify any entry. If the implementer changes any entry anyway (for
example normalising date lines), the full CLAUDE.md audit is required in the same commit: re-scan with suppressions
disabled, delete fixed entries from all four places, keep CVE/GHSA aliases in sync.

---

## 4. Implementation Plan

| Phase | Content | Commits |
| --- | --- | --- |
| 1: Playwright specs | N/A. No new user-facing behaviour; #2091 reuses existing specs, validated in 3.3.2 | none |
| 2: Backend | #1506 (`utils` + `network` seam), sibling timeout subtest, plus any lint fixes surfaced in commit 8 | 1, 2, 8 |
| 3: Frontend | N/A | none |
| 4: CI / tooling / integration | #2112, #2091, #1483, #2119 | 3-10 |
| 5: Docs | Folded into each commit (`docs/ci/toolchain-image.md`, workflow/script comments). The orchestrator adds the CLAUDE.md DoD line for `make lint-plugins` | in 3, 9 |

Complexity estimate: #1506 S-M (two packages) · sibling subtest XS · #2112 fix S, canary M · #2091 script S, triage
M-L (iteration-bound) · #1483 CodeQL M, local scanners plus fixes M (finding-count dependent), CI wiring and guard M
· #2119 M.

---

## 5. Priorities & Ordering (CLAUDE.md Findings Triage)

All five are our own findings, not user-submitted issues, and none is a new feature. The "bug fixes before new
`feat`" rule is satisfied trivially. Ordering among them is by severity, then by how much each one unblocks the rest
of this PR. No finding is critical or high, so none needs its own priority PR.

| Order | Issue | Sev. | Why here |
| --- | --- | --- | --- |
| 1 | #1506 (commits 1-2) | medium | Flaky backend unit test. It can randomly fail every later commit's CI run on this PR. Smallest change, so it goes first. Commit 2 is the same anti-pattern in `internal/security` (formerly F3). |
| 2 | #2112 (commits 3-4) | medium | Root cause already proven. Real incident history (#2110 stale pin broke every downstream check). The key change triggers a toolchain build plus a bot pin commit on the PR run, so land it early and let the pin settle before the long-running #2091 dispatch loops. |
| 3 | #2091 (commits 5-6) | medium | Highest wall-clock cost, and it needs manual CI dispatch iterations. Its script commit (5) goes first; triage (6) can run while 7-10 are being implemented. Triage is local E2E work and dispatches, while 7-10 edit different files, except that 5 and 9/10 both touch `quality-checks.yml` (see the concurrency note). |
| 4 | #1483 (commits 7-9) | low | Coverage gap (a plugin alert only visible in CI). Commit 8 may surface existing lint/Semgrep findings, which are fixed there before commit 9 enforces in CI. |
| 5 | #2119 (commit 10) | low | The overdue entries are already cleaned up (2026-12-04). Nothing lapses before 2027-01-01, so the guard is last. |

Concurrency note for the orchestrator: commits 4, 5, 9 and 10 all edit `.github/workflows/quality-checks.yml`, and
commits 8, 9 and 10 all edit `lefthook.yml`. Implement them sequentially, never as parallel dispatches on the same
working tree.

---

## 6. Commit Slicing Strategy

**Decision:** one PR (`fix/ci-reliability-bundle` into `development`), 10 ordered logical commits, plus the
`sync-pin-on-pr` bot pin commit and the orchestrator's CLAUDE.md line. Each commit builds and passes its own gate.
The PR passes the full Definition of Done before merge.

| # | Commit message | Issue | Scope / files | Depends on | Validation gate |
| --- | --- | --- | --- | --- | --- |
| 1 | `fix(ci): make DNS lookups fail fast on a finished context` | #1506 | `backend/internal/network/safeclient.go` (`LookupHostIPs`, two call sites), new `backend/internal/network/lookup_test.go`, `backend/internal/network/safeclient_test.go` (drop `contains`), `backend/internal/utils/url_testing.go`, `backend/internal/utils/url_testing_security_test.go` | none | `go test ./internal/utils/ ./internal/network/ -run 'ResolveAllowedIP\|SSRFSafeDialer\|LookupHostIPs' -count=50 -race` 50/50; `go test ./internal/utils/... ./internal/network/...`; `make lint-fast`; `go build ./...` |
| 2 | `fix(ci): make the URL validator timeout option test assert something` | #1506 (sibling) | `backend/internal/security/url_validator_test.go` (lines 268-278) | none | `go test ./internal/security/ -run TestValidateExternalURL_Options -count=20 -race`; `make lint-fast` |
| 3 | `fix(ci): keep apk logs out of the toolchain image so rebuilds reproduce` | #2112 | `Dockerfile` (toolchain-runtime + final stage `--no-logfile`), `.docker/scripts/strip-openssl.sh`, `.github/workflows/toolchain-image.yml` (comment), `docs/ci/toolchain-image.md` | none | `bash scripts/toolchain-key.sh` prints a new key; `bats scripts/tests/toolchain-key.bats scripts/tests/verify-toolchain-pin.bats`; `tools/dockerfile_check.sh Dockerfile`; local `docker buildx build --target toolchain-runtime --platform linux/amd64` twice with `--no-cache-filter toolchain-runtime` to OCI tar, index digests equal (manual, before commit 4 exists); `actionlint`. After the push: the bot pin commit lands and `verify-toolchain-pin` is green (re-run it by hand if the `GITHUB_TOKEN` fallback warning appears) |
| 4 | `fix(ci): add a reproducibility canary to the toolchain image build` | #2112 | `scripts/ci/toolchain-determinism-canary.sh`, `scripts/tests/toolchain-determinism-canary.bats`, `.github/workflows/toolchain-image.yml` (canary step), `.github/workflows/quality-checks.yml` (`toolchain-key-tests` job) | 3 | `bats scripts/tests/toolchain-determinism-canary.bats`; `shellcheck --severity=error`; `actionlint`; the canary step must run on a push where the key changed. If commit 4 is pushed alone after the key already published (`should_build=false`), it does not run; in that case trigger `workflow_dispatch` on `toolchain-image.yml` for the branch and confirm the step is green |
| 5 | `fix(ci): count the shard-1 pre-step when balancing security shards` | #2091 | `scripts/ci/shard-security-specs.sh`, `scripts/ci/shard-security-specs.test.sh`, `.github/workflows/quality-checks.yml` (new self-test job) | none | `bash scripts/ci/shard-security-specs.test.sh` all ok; `--report` shows the pre-step line; manifest unchanged (`git diff --exit-code scripts/ci/security-shard-manifest.txt`) |
| 6 | `fix(ci): unpin bypass-independent security specs and rebalance shards` | #2091 | `scripts/ci/shard-security-specs.sh` (`CHAIN_SECURITY` trimmed or removed), `scripts/ci/security-shard-manifest.txt` (regenerated), `.github/workflows/e2e-tests-split.yml` (comments only) | 5 | Section 3.3.2: local fresh-container triage; `--report` max/min ≤ 1.3 including the pre-step; self-test green; **dispatch** `E2E Tests` (`test_category=security`, `browser=all`) on the branch, all 9 security jobs green |
| 7 | `fix(ci): scan every Go workspace module in the local CodeQL run` | #1483 | `scripts/lib/go-work-modules.sh`, `scripts/tests/go-work-modules.bats`, `scripts/pre-commit-hooks/codeql-go-scan.sh`, `scripts/security/codeql-findings-gate.sh`, `scripts/security/tests/codeql-findings-gate.bats`, `scripts/security/testdata/case9-*`, `scripts/ci/check-codeql-parity.sh`, `.claude/skills/security-scan-codeql-scripts/run.sh` | none | `bats scripts/tests/go-work-modules.bats scripts/security/tests/codeql-findings-gate.bats`; `bash scripts/ci/check-codeql-parity.sh`; `lefthook run codeql` (after `bash scripts/install-codeql.sh` if needed) passes the extraction-parity check, and the SARIF contains `agent/` or `plugins/powerdns/` URIs in its artifacts list; no `plugins/powerdns/go.sum` left in the working tree |
| 8 | `fix(ci): run lint, vet, Semgrep and govulncheck on agent and plugin modules` | #1483 | `scripts/pre-commit-hooks/golangci-lint-fast.sh`, `lefthook.yml` (`go-vet-plugins`), `Makefile` (`lint-plugins`), `scripts/pre-commit-hooks/semgrep-scan.sh` (targets), `scripts/security-scan.sh`, `scripts/scan-gorm-security.sh` (header); plus fixes for every finding surfaced in `agent/` or `plugins/powerdns/` | 7 (`go-work-modules.sh`) | `make lint-backend lint-agent lint-plugins` clean; `bash scripts/pre-commit-hooks/semgrep-scan.sh` clean; `bash scripts/security-scan.sh` clean; `bash scripts/ci/check-semgrep-parity.sh`; `make plugin-powerdns`; `cd agent && go test ./...` for any agent fixes |
| 9 | `fix(ci): enforce lint on the plugin module in CI and guard scanner coverage` | #1483 | `.github/workflows/quality-checks.yml` (plugin golangci-lint step + coverage-guard job), `scripts/ci/check-scanner-module-coverage.sh`, `scripts/tests/check-scanner-module-coverage.bats`, `lefthook.yml` (guard hook); optionally the orchestrator's CLAUDE.md DoD line | 8 | `bash scripts/ci/check-scanner-module-coverage.sh` exit 0; its bats (pass, missing-lint-step, missing-Semgrep-target, GORM-in-non-backend fixtures); `shellcheck`; `actionlint`; on the PR, the new plugin lint step is green |
| 10 | `fix(ci): fail CI when a vulnerability suppression passes its review date` | #2119 | `scripts/ci/check-suppression-expiry.sh`, `scripts/tests/check-suppression-expiry.bats`, `.github/workflows/quality-checks.yml`, `.github/workflows/repo-health.yml`, `lefthook.yml` | none | `bats scripts/tests/check-suppression-expiry.bats` (all 20 cases in §3.5); `bash scripts/ci/check-suppression-expiry.sh` exit 0 on the live tree; `TODAY=2027-01-02 bash scripts/ci/check-suppression-expiry.sh` exits 1 and names all 8 grype entries, 7 trivy IDs and 3 SECURITY.md headings; `shellcheck`; `actionlint`; `git diff --exit-code .grype.yaml .trivyignore SECURITY.md audit-ci.json frontend/audit-ci.json` (no entries touched) |

All commands run in the foreground (CLAUDE.md Execution Discipline). Dispatch prompts must say so explicitly.

Suggested owners: 1, 2 and 8 are `backend-dev` (8 includes fixing every surfaced finding; `devops` reviews the
script edits). 3, 4, 5, 7, 9 and 10 are `devops`. 6 is `playwright-dev` (triage) plus `devops` (manifest). The main
session adds the CLAUDE.md DoD line.

### PR-level Definition of Done (run once by `qa-security` or the main session)

- Targeted E2E: none required locally beyond the 3.3.2 triage. The commit-6 CI dispatch is the E2E gate.
- GORM scan: **not triggered** (no models, queries or migrations change). Commits 1-2 touch
  `backend/internal/{utils,network,security}` only, and commit 8's fixes are expected in `agent/` and
  `plugins/powerdns/`. Run the scan anyway if commit 8 ends up touching any GORM query.
- `bash scripts/local-patch-report.sh`. The new `network.LookupHostIPs` and every changed call site must be
  covered, and so must any agent or plugin code changed in commit 8.
- Security scans: CodeQL/Trivy deferred to CI (pure `fix:` scope with no new feature surface). Commit 7 itself runs
  local CodeQL as its gate.
- `lefthook run pre-commit`; `make lint-backend lint-agent lint-plugins` after the last edit.
- `scripts/go-test-coverage.sh` ≥ 85%; `scripts/agent-test-coverage.sh` if commit 8 changed `agent/`. Frontend
  coverage unaffected.
- `cd backend && go build ./...`; `make plugin-powerdns`. Frontend build unaffected.

### Rollback and contingency

- Each commit is independently revertible. Commits 5 and 6 revert together if the rebalanced manifest proves
  unstable in nightly runs. Commit 6 alone can be reverted, which restores the old pinned manifest.
- If commit 6's triage is blocked (E2E stack issues, or more than 2 failed dispatch iterations), ship commits 1-5 and
  7-10, drop commit 6 from the PR, keep #2091 open, and file F1. Commit 5 still adds value (self-test in CI,
  pre-step accounting).
- If the canary (commit 4) flakes for an unrelated reason (GHA cache eviction mid-run), do **not** set
  `continue-on-error` and do not weaken it to a warning. The canary script already exits 2 (tooling) distinctly from
  1 (mismatch), so triage is obvious. Re-run the job.
- If commit 8 surfaces a security-relevant finding: pause commit 8, notify the orchestrator (private advisory plus a
  separate `fix(security)` PR per CLAUDE.md, which takes priority), then resume. Commits 9-10 wait for 8.
- Toolchain pin lifecycle (corrected from revision 1):
  - The build and the bot pin commit happen on the **PR run** triggered by the first push containing commit 3.
    `sync-pin-on-pr` pushes the pin commit to `fix/ci-reliability-bundle`; pull it before adding further commits.
  - If `TOOLCHAIN_BOT_TOKEN` is missing, the push falls back to `GITHUB_TOKEN`, checks do **not** re-trigger, and
    `verify-toolchain-pin` must be re-run by hand on the new head.
  - On **merge**, the push run on `development` sees `:<key>` already published (`should_build=false`) and reuses
    the digest. Merging does not rebuild and creates no further pin commit.
  - Reverting commit 3 after merge restores the old key. Its image still exists in GHCR, so the next run reuses
    it, and the pin bot re-pins it on the revert PR.

---

## 7. Follow-up Issues for the Orchestrator to File After Implementation

Do **not** file these during planning. File each one that still applies after the PR's implementation lands, and
include a link to this PR. F3 and F5 from revision 1 are now in scope (commit 2 and the orchestrator CLAUDE.md line),
so those IDs are retired.

| # | Condition | Title (suggested) | Sev. | Notes |
| --- | --- | --- | --- | --- |
| F1 | If any spec remains in `CHAIN_SECURITY` after commit 6 | Security E2E: per-spec admin-whitelist fixture to remove the remaining break-glass bypass dependency | medium | The deeper fix from #2091 option 1. List the residual specs and their failure symptoms from the triage table. |
| F2 | Always | Toolchain image: periodic full `--no-cache` double-build determinism canary (Go compile layers) | low | Commit 4 only re-runs the runtime stage. A weekly or dispatch job building twice with `--no-cache` would catch Go/CGO compile nondeterminism (clang/gcc/musl-dev in `crowdsec-inline` are floor- or un-pinned `apk` packages). |
| F4 | Always | govulncheck is not run by any CI workflow, for any Go module | **medium** | Commit 8 extends only the local `scripts/security-scan.sh`. Trivy/Grype cover shipped binaries, but source-level reachability analysis for `backend`/`agent`/`plugins` is never enforced in CI. |
| F6 | Always | Toolchain image: same-repo PR builds publish `:latest` | low | `toolchain-image.yml:271-278` tags `:latest` whenever `SAME_REPO == true`, including PR runs, so `:latest` can point at an unmerged recipe (it will during this PR). Consumers pin by digest, so impact is low. Suggested fix: publish `:latest` only from push runs on `development`/`main`. |

Existing issue to keep open: **#1979** (grype/trivy list drift). Commit 10 checks dates only. It must not try to
reconcile the two lists.

---

## 8. Acceptance Criteria

1. `TestResolveAllowedIP_ContextAlreadyDone` and `TestLookupHostIPs_ContextAlreadyDone` pass 50/50 under
   `-race -count=50`, and a wrong error type fails them. Every SSRF-guarded lookup in `utils` and `network` goes
   through `network.LookupHostIPs`, which checks `ctx.Err()` first. No duplicate `contains` test helpers remain in
   either package. The `WithTimeout` subtest in `internal/security` asserts the option without DNS.
2. Two `toolchain-runtime` builds of the same key, run at different wall-clock seconds, produce identical OCI index
   digests. The canary step enforces this on every toolchain build. No `/var/log/apk.log` exists in
   `toolchain-runtime`. `docs/ci/toolchain-image.md` no longer lists #2112 as a known gap and explains floor-driven
   digest changes.
3. `shard-security-specs.sh --report` shows heaviest/lightest ≤ 1.3, shard-1 pre-step included. The self-test runs in
   `quality-checks.yml`. A dispatched security E2E run is green on all 9 jobs.
4. Local `lefthook run codeql` analyses `backend`, `agent` and `plugins/powerdns` (repo-root-relative SARIF paths),
   ignores `.claude/worktrees/**`, and leaves no `plugins/powerdns/go.sum` behind. golangci-lint (full and fast), go
   vet, Semgrep full scan and local govulncheck cover all three modules. Every finding they surfaced is fixed.
   `check-scanner-module-coverage.sh` fails CI if a future `go.work` module is not covered. CLAUDE.md's DoD names
   `make lint-plugins`.
5. `check-suppression-expiry.sh` passes today, despite the bracketed earlier dates in `.trivyignore` and the
   lowercase/`Reported:`/`Discovered:` text in `SECURITY.md`. It fails, naming each entry, when `TODAY` is past any
   `.grype.yaml` / `.trivyignore` / `SECURITY.md` review date. It rejects unrecognized `.trivyignore` lines, and it
   runs on every PR and daily in `repo-health.yml`. No suppression entry was modified.
6. Every commit subject uses `fix(ci):`. No session IDs or links appear in commits or the PR body. The full DoD
   passes.
