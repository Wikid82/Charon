# Credit Outside Contributors in GitHub Release Notes: Plan

Date: 2026-12-18. Status: **Rev 2**. Rev 2 applies the Supervisor's Rev 1 review:

- First-timer status now comes from merged-PR history (B1).
- Concurrency is keyed by target, and the body is checked again right before writing (B2).
- A login denylist backs up the gating (B3).
- Folded-in nits: a broader AG1 guard, a cheap precheck before the full-history checkout, a 404 on a draft treated as skip, a `null` PR tolerated, and the non-latest recovery case documented.
Scope: CI-only. A new standalone workflow appends a short "Thanks" section to each published GitHub release. It credits outside contributors: people who reported an issue that a shipped PR closes, and people who authored a shipped PR. Nothing here ships in the Charon container.

The previous spec (StyxWorks org move) is archived at `docs/plans/archive/styxworks_org_move_spec.md`.

---

## 1. Introduction

### 1.1 Objectives

1. When a release is published, add a `## 🙏 Thanks` section to its GitHub release body. The section credits each outside contributor once.
2. Never credit maintainers. Anyone whose `authorAssociation` is `OWNER`, `MEMBER` or `COLLABORATOR` is left out, and so is every non-human account.
3. Never delay, block or risk a release. Crediting runs after the release is public, in its own workflow, and only edits the body text.
4. Let the maintainer re-run or backfill credits for any published release by hand, including a forced rewrite of the section.

### 1.2 Non-goals and anti-goals

| # | Statement | Why |
| --- | --- | --- |
| **AG1** | **Credits never reach Charon's in-app "What's New" changelog.** This feature must not read or write `backend/internal/changelog/**`, `backend/internal/changelog/data/changelog.json`, `scripts/generate-changelog.sh`, `scripts/ci/check-changelog-data.sh`, or the frontend changelog modal. No GitHub login may ever be embedded in the Charon binary or shown in its UI. | Charon is self-hosted and does not need a GitHub account. Crediting someone inside GitHub is fine: they chose to be visible there. Putting their GitHub identity in the app's UI would show it to every self-hosted admin, who never asked for it, and the person never agreed to it. This is a **standing privacy principle for the project**, not just a rule for this feature. A bats guard enforces it (section 3.7). |
| NG1 | No credit for commenters, reviewers, or people who reacted to an issue. | Only authors of issues closed by a shipped PR, and authors of shipped PRs, are in scope. |
| NG2 | No parsing of `(#NNN)` out of commit subjects. | Squash subjects can hold two references, for example `fix: … (#2329) (#2338)`. A regex cannot tell the issue from the PR. |
| NG3 | No changes to `release-please.yml`, `release-assets.yml`, `release-please-config.json`, or anything else on the release-cutting path. | Approach C (section 2.4). |
| NG4 | No `docs/features.md` entry. | This is a community courtesy in CI, not a product feature. |

### 1.3 Requirements (EARS)

| ID | Type | Requirement |
| --- | --- | --- |
| R1 | Event-driven | **When** a release is published by a person (`release: published`), the system shall credit that release. |
| R2 | Event-driven | **When** a `release-please` run on `main` completes, or a manually dispatched `Release Assets` run completes, the system shall credit the latest published release if it is not credited yet. |
| R3 | Event-driven | **When** the maintainer dispatches the workflow with a version and a mode, the system shall preview (`dry-run`), add if missing (`add`), or rewrite (`replace`) the section for `vX.Y.Z`. |
| R4 | Ubiquitous | The system shall credit only people whose login is a GitHub `User`, whose `authorAssociation` is not `OWNER`, `MEMBER` or `COLLABORATOR` on any item in the release, and who is not listed in `CREDIT_EXCLUDE_LOGINS`. |
| R4a | Ubiquitous | The system shall mark a person as a first-time contributor only when every merged PR they have in this repo, up to this release's tag date, is in this release. |
| R5 | Ubiquitous | The system shall list each login at most once per release. |
| R6 | State-driven | **While** no one is eligible, the system shall not show a `## 🙏 Thanks` heading. |
| R7 | Unwanted behavior | **If** a closing issue belongs to another repository, **then** the system shall skip it. |
| R8 | Unwanted behavior | **If** any GitHub lookup fails after retries, **then** the system shall leave the release body unchanged and fail its own run. |
| R9 | Unwanted behavior | **If** the release body already holds a credit block, **then** an automatic run shall not change it. |
| R10 | Ubiquitous | The system shall never touch release assets, the tag, the draft flag, the "latest" flag, or the release title. |

---

## 2. Research Findings

### 2.1 Existing release pipeline (verified in the repo)

| # | Finding | Evidence |
| --- | --- | --- |
| F1 | release-please creates each release as a **draft** (`"draft": true`). `release-assets.yml` signs the SBOM, uploads it, and then publishes the draft with `gh api -X PATCH …/releases/{id} -f draft=false -f make_latest=legacy`. | `release-please-config.json`, `.github/workflows/release-assets.yml` (publish job, step "Verify the draft copies and publish") |
| F2 | **That publish runs with `GITHUB_TOKEN`** (`GH_TOKEN: ${{ github.token }}`). Events caused by `GITHUB_TOKEN` never start new workflow runs. The only exceptions are `workflow_dispatch` and `repository_dispatch`. ARCHITECTURE.md already records this for tags: "release-please creates tags with `GITHUB_TOKEN`, and events from that token never start workflows." | `release-assets.yml` publish job env; `ARCHITECTURE.md` "Release Workflow" step 4 |
| F3 | Because of F2, **`on: release: types: [published]` alone would never fire for an automated release.** It fires only when a person publishes a draft, for example from the web UI after a failed run. The chosen trigger stays in place for that case, and a `workflow_run` trigger is added for the automated path (section 3.1). The workflow is still standalone, and the existing workflows are not edited. `workflow_run` is not subject to the `GITHUB_TOKEN` rule: the `release-please` run was started by a person's push to `main`. | GitHub Actions docs, "Triggering a workflow from a workflow" |
| F4 | `release-assets.yml` runs as a reusable workflow **inside** the `release-please` run (`uses: ./.github/workflows/release-assets.yml`). The `release-please` run therefore completes only after the publish job ends, so a `workflow_run: completed` on `release-please` sees the published release. Recovery dispatches of `release-assets.yml` (`mode=publish`) are separate runs named `Release Assets`. | `.github/workflows/release-please.yml` job `release-assets` |
| F5 | The repo uses immutable releases ("Immutable releases stay on"). Immutability locks the tag and assets. GitHub still allows the release title and notes to be edited after publishing. Commit 3's validation gate confirms this with a live backfill (section 6). | `release-assets.yml` header comment; GitHub docs, "Immutable releases" |
| F6 | `scripts/generate-changelog.sh` finds the previous tag by walking `git tag -l 'v*' --sort=v:refname`. It uses `prev..tag`, or the bare `tag` for the first tag, with `git log --no-merges`. | `scripts/generate-changelog.sh` lines ~150–176 |
| F7 | `scripts/ci/release-assets.sh` is the model for this feature: one script with subcommands, `parse_flags`, `die_usage` (exit 2) and `fail` (exit 1), a `retry` subcommand, and env-var seams for tests. Its bats file puts logging `gh`/`docker` stubs on `PATH` (`stub_bin`). | `scripts/ci/release-assets.sh`, `scripts/tests/release-assets.bats` |
| F8 | `parse_flags` and the retry loop live only in `release-assets.sh`. The new script needs both. Per CLAUDE.md "DRY … after the second occurrence", they move to `scripts/ci/lib/` (Commit 1). `scripts/ci/lib/workflow-yaml-asserts.sh` sets the pattern for a sourced lib: it defines functions only and does not `set -euo pipefail`. | `scripts/ci/lib/` |
| F9 | CI runs the release-assets bats and shellcheck in `quality-checks.yml` job "Cosign CI helper (shell + bats)". That job already installs `jq`. `scripts/tests/workflow-run-expressions.bats` has one test per workflow and fails on any `${{ }}` inside a `run:` block (GH #2177). | `.github/workflows/quality-checks.yml` ~L268–284 |
| F10 | `scripts/ci/` is in `.dockerignore`. The repo has no `.codecov.yml`, and bats is not measured for coverage. No ignore file needs a change. | `.dockerignore:171` |
| F11 | Recent releases hold 12–232 non-merge commits (v0.51.11: 12, v0.52.0: 232, v0.54.0: 199). | `git log --no-merges prev..tag \| wc -l` |
| F12 | `scripts/generate-changelog.sh` moves `feat(ci)`/`fix(ci)` into its `other` bucket (`internal_scope_re`). That is why `feat(ci)` would add no visibility over `chore(ci)` (section 7.1). | `scripts/generate-changelog.sh` `internal_scope_re` |

### 2.2 Validated lookup mechanism (tested live before this spec; formalized here, not redesigned)

1. **Range:** the commits in `prev_tag..tag` (`git log --no-merges <range> --pretty=%H`).
2. **Commit to PR:** `gh api repos/{owner}/{repo}/commits/{sha}/pulls`. This mapped squash commit `c16f3979b2c9…` to PR #2338. **Refinement:** the endpoint lists every PR that contains the commit, so after a promotion it also returns the `nightly → main` promotion PR, and open PRs can appear too. The script keeps only PRs with `merged_at != null`. Promotion and propagation PRs are opened by `github-actions[bot]`, so the bot filter drops them as authors. Any issues they close are still fixed in this release, so crediting those reporters is correct.
3. **PR details:** one GraphQL query per PR returns the author, the `authorAssociation`, and `closingIssuesReferences` with each issue's author and `authorAssociation`. Live result: PR #2338 author `MEMBER` (gated); issue #2329 author `NONE` (credited).
4. **Eligibility:** `authorAssociation ∉ {OWNER, MEMBER, COLLABORATOR}`.
5. **Bots:** only `author.__typename == "User"` is eligible (section 3.4). This covers `Bot`, `Mannequin` and null/ghost authors.
6. **Cross-repo closing references:** skip an issue unless `repository.nameWithOwner` matches this repo, ignoring case.

### 2.3 External API notes

- **REST `commits/{sha}/pulls`** needs `contents: read` and `pull-requests: read`.
- **GraphQL** with `GITHUB_TOKEN` follows the job's `permissions:`. `pullRequest` needs `pull-requests: read`. Issue nodes inside `closingIssuesReferences` need `issues: read`.
- **Edit a release body** (`gh release edit --notes-file`, which is `PATCH /releases/{id}`) needs `contents: write`.
- **Rate budget:** `GITHUB_TOKEN` gets 1,000 REST requests per hour per repo. A 232-commit release costs about 232 REST calls, about 30 GraphQL queries, and 2–3 release calls, which fits easily. Section 8 covers a release too large for that.
- **`authorAssociation`** is computed by GitHub when the query runs, not when the item was created. This has two consequences:
  - **It cannot detect first-timers.** Crediting runs days after merge, and backfills run months later. By then GitHub has normally reclassified a `FIRST_TIME_CONTRIBUTOR` as `CONTRIBUTOR`, so the 🎉 line would almost never fire. First-timer status therefore comes from history (section 3.5a), not from this field. `FIRST_TIME_CONTRIBUTOR`/`FIRST_TIMER` still count only as non-gated values.
  - **The safe direction.** Someone who later joined the org is gated on backfill.
- **Private org membership is not visible to `GITHUB_TOKEN`.** A member whose membership is private can come back as `CONTRIBUTOR` or `NONE` instead of `MEMBER`. The live validation in 2.2 ran under the maintainer's own `gh` auth, which can see private membership, so it does not show what the workflow will see. Two mitigations cover this:
  - The `CREDIT_EXCLUDE_LOGINS` denylist (3.5, step 4) is a second gate behind `authorAssociation`.
  - A post-merge check runs under the workflow's own token (Phase 4).
  - Making org membership public would also fix it at the source. That is optional, and the maintainer's choice.
- **Search API** (`search/issues`, used for first-timer detection) allows 30 requests per minute for an authenticated token. It is called once per credited PR author, which is a handful per release, through `retry_cmd`.
- **Release body limit:** 125,000 characters. The script fails, without editing, if the new body would exceed it.

### 2.4 Approaches considered (decided with the user; recorded here for reference)

| | Approach | Verdict |
| --- | --- | --- |
| A | Add a step to `release-assets.yml`'s `publish` job | **Rejected.** It puts an optional, best-effort extra in the same failure domain as signed-asset publishing. |
| B | Add a new job to `release-please.yml`'s dependency chain | **Rejected.** It still gates on, and runs in sequence with, the release-cutting path for no benefit. |
| **C** | **New standalone workflow `.github/workflows/credit-contributors.yml`** that runs after the release is public | **Chosen.** It is fully decoupled, cannot block or delay a release, and only edits text. F3 adds `workflow_run` beside `release: published` without breaking that isolation. |

### 2.5 ARCHITECTURE.md check

ARCHITECTURE.md has a "Release Workflow" section that lists every step after the release PR is merged. A new automated step there is an integration point, so **Commit 4 adds one step**. The Changelog Subsystem section also gets one sentence recording AG1. No other part of ARCHITECTURE.md changes: no tech stack, directory layout, or runtime change.

---

## 3. Technical Specifications

There is no HTTP API, database, or frontend change. The "API" here is the script's CLI contract and the GitHub APIs it calls.

### 3.1 Workflow: `.github/workflows/credit-contributors.yml`

```yaml
# Credits outside contributors in GitHub release notes (never in the in-app
# What's New changelog; see scripts/ci/credit-contributors.sh header).
# Logic lives in scripts/ci/credit-contributors.sh.
name: Credit Contributors

on:
  release:
    types: [published]            # a person published a draft (GITHUB_TOKEN publishes never fire this)
  workflow_run:
    workflows: [release-please, Release Assets]
    types: [completed]            # automated publish path (see F2/F3)
  workflow_dispatch:
    inputs:
      version:
        description: "Release version X.Y.Z to credit"
        type: string
        required: true
      mode:
        description: "dry-run previews only; add writes the section if missing; replace rewrites it"
        type: choice
        options: [dry-run, add, replace]
        default: dry-run

permissions: {}

# Keyed by target so a backfill dispatch for one version can never be replaced by
# an automatic run for another (GitHub keeps one running and one pending run per
# group and cancels the older pending one). Automatic workflow_run triggers all
# share the "latest" group, where replacing a pending run loses nothing because
# each one resolves releases/latest again. A race between two groups on the same
# tag is closed by the re-check right before the write (section 3.3, run step 5).
concurrency:
  group: credit-contributors-${{ github.event.release.tag_name || (inputs.version && format('v{0}', inputs.version)) || 'latest' }}
  cancel-in-progress: false

jobs:
  credit:
    name: Credit outside contributors
    runs-on: ubuntu-latest
    timeout-minutes: 20
    if: >-
      github.event_name != 'workflow_run' ||
      (github.event.workflow_run.head_branch == 'main' &&
       (github.event.workflow_run.event == 'push' ||
        github.event.workflow_run.event == 'workflow_dispatch'))
    permissions:
      contents: write        # edit the release body; read commits and tags
      pull-requests: read    # commits/{sha}/pulls, GraphQL pullRequest, PR search
      issues: read           # closingIssuesReferences issue authors
    env:
      GH_TOKEN: ${{ github.token }}
      REPO: ${{ github.repository }}
      EVENT_NAME: ${{ github.event_name }}
      EVENT_TAG: ${{ github.event.release.tag_name }}
      INPUT_VERSION: ${{ inputs.version }}
      INPUT_MODE: ${{ inputs.mode }}
      REF: ${{ github.ref }}
      CREDIT_EXCLUDE_LOGINS: ${{ vars.CREDIT_EXCLUDE_LOGINS }}   # optional, comma-separated
    steps:
      # Shallow checkout: enough to run the script. Most runs end at the precheck.
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7
        with:
          persist-credentials: false
          fetch-depth: 1
      - name: Resolve the release to credit
        id: target
        run: |
          set -euo pipefail
          scripts/ci/credit-contributors.sh resolve-target \
            --event "$EVENT_NAME" --event-tag "$EVENT_TAG" \
            --version "$INPUT_VERSION" --mode "$INPUT_MODE" \
            --ref "$REF" --repo "$REPO" >> "$GITHUB_OUTPUT"
      - name: Check whether work is needed
        id: precheck
        if: steps.target.outputs.tag != ''
        env:
          TAG: ${{ steps.target.outputs.tag }}
          MODE: ${{ steps.target.outputs.mode }}
          ON_MISSING: ${{ steps.target.outputs.on_missing }}
        run: |
          set -euo pipefail
          scripts/ci/credit-contributors.sh precheck --repo "$REPO" --tag "$TAG" \
            --mode "$MODE" --on-missing "$ON_MISSING" >> "$GITHUB_OUTPUT"
      # Full history and every v* tag, only when the range must be walked.
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7
        if: steps.precheck.outputs.needed == 'true'
        with:
          persist-credentials: false
          fetch-depth: 0
      - name: Credit contributors
        if: steps.precheck.outputs.needed == 'true'
        env:
          TAG: ${{ steps.target.outputs.tag }}
          MODE: ${{ steps.target.outputs.mode }}
        run: |
          set -euo pipefail
          scripts/ci/credit-contributors.sh run --repo "$REPO" --tag "$TAG" --mode "$MODE"
```

Notes:

- **Event payload fields.**
  - `release` events use `github.event.release.tag_name` (for example `v0.55.0`). `github.event.release.id`, `.draft` and `.body` exist too, but the script fetches the release again so every path works the same way.
  - `workflow_run` events use `github.event.workflow_run.{name, event, head_branch, head_sha, conclusion}`. A run's `conclusion` is not used: the script checks the release state directly, so a failed `release-please` run whose release stayed a draft resolves to "nothing to do".
  - `workflow_dispatch` uses `inputs.version` and `inputs.mode`.
- **The `workflow_run` filter.** The `if:` keeps `release-please` push runs on `main` and `Release Assets` recovery dispatches from `main`. It drops the daily `Release Assets` schedule (the stuck-drafts check) and any `pull_request` run. `workflow_run` always runs the default-branch copy of this file.
- **Expressions.** Every expression goes through `env:`, and none appear inside a `run:` block (GH #2177; enforced by `workflow-run-expressions.bats`).
- **No PR code.** No PR code is checked out or run. `workflow_run` and `release` both run the code on `main`.
- **`concurrency` (B2).** The group is keyed by target:
  - `release` runs key on `vX.Y.Z` from the event.
  - Dispatches key on `v` + `inputs.version`, so `0.55.0` and `v0.55.0` share one group.
  - Automatic `workflow_run` triggers share `latest`.

  GitHub keeps one running and one pending run per group, and a newer pending run cancels the older one. With a single fixed group, a pending backfill dispatch (`add v0.50.0`) would be cancelled by the next automatic trigger, which only ever resolves `releases/latest`, and the backfill would be lost. With per-target groups, a pending run can only be replaced by a run for the same target, or by another `latest` run, and nothing is lost in either case. Two groups can still run against the same tag at once, for example a `latest` run and a dispatch for the same version. `run` closes that race by fetching the body again and re-checking the markers immediately before the write (3.3, step 5).
- **Two checkouts.** A shallow checkout runs `resolve-target` and `precheck`. The full-history checkout (`fetch-depth: 0`, every `v*` tag) runs only when `precheck` reports `needed=true`. Most runs are triggered by an ordinary push to `main` whose latest release is already credited, so they end after one API call without fetching history.
- **`CREDIT_EXCLUDE_LOGINS` (B3)** comes from an optional repository **variable** (`vars.`, not a secret: logins are public). When it is unset, the gate rests on `authorAssociation` alone. Phase 4 decides whether it must be set.
- **Non-latest recovery publish.** A `Release Assets` recovery dispatch that publishes an older version starts a `workflow_run` that credits `releases/latest`, not the version that dispatch just published. This is expected. Credit the older version with a manual `workflow_dispatch` (`mode=add`).
- **Failure handling (R8).** The job has no `continue-on-error`. Nothing depends on this workflow: it is not a required check, it never runs on PRs or pushes, and it shares no job graph with the release. A failure only marks this workflow's own run red. That red run is the signal the maintainer needs to re-dispatch. Hiding it with `continue-on-error` would make a missed credit invisible. The script never writes a partial section: any lookup failure aborts before the edit, so the release body stays untouched and the next trigger or a dispatch retries cleanly.

### 3.2 Target resolution (`resolve-target`)

| Event | Tag | Mode | Guard |
| --- | --- | --- | --- |
| `release` | `--event-tag` (must match `^v[0-9]+\.[0-9]+\.[0-9]+$`) | `add` | none |
| `workflow_run` | `gh api repos/{repo}/releases/latest --jq .tag_name` | `add` | If there is no latest release (404), print `tag=` and exit 0. |
| `workflow_dispatch` | `v` + `--version` (must match `X.Y.Z`, as in `release-assets.sh check-version`) | `--mode` | `add`/`replace` require `--ref refs/heads/main` (exit 2 otherwise). `dry-run` works from any ref. |

Output goes to `$GITHUB_OUTPUT` as:

- `tag=<vX.Y.Z or empty>`
- `mode=<dry-run|add|replace>`
- `on_missing=<skip|fail>`: `skip` for `release` and `workflow_run`, `fail` for `workflow_dispatch`, where a missing release is most likely a typo in the version.

`releases/latest` excludes drafts and prereleases, and `make_latest=legacy` keeps it pointing at the newest semver release. On first deployment, the first `workflow_run` therefore credits only the current latest release. Older releases are backfilled by dispatch if wanted.

### 3.3 Script: `scripts/ci/credit-contributors.sh`

The script follows `release-assets.sh` conventions: `set -euo pipefail`; it sources `scripts/ci/lib/cli-common.sh` for `parse_flags`, `die_usage`, `fail` and `retry_cmd`; it exits 0 on success, 1 on failure, and 2 on a usage or guard error; results go to stdout and diagnostics to stderr. The header comment lists the subcommands, the test seams, and **AG1 verbatim**.

| Subcommand | Input | Output | Side effects | Pure? |
| --- | --- | --- | --- | --- |
| `resolve-target --event E --event-tag T --version V --mode M --ref R --repo O/N` | flags | `tag=…` and `mode=…` lines | `gh api …/releases/latest` (workflow_run only) | no |
| `precheck --repo O/N --tag vX.Y.Z --mode M --on-missing skip\|fail` | flags | `needed=true\|false` | one `gh release view` (see "Release lookup" below) | no |
| `commit-range --tag vX.Y.Z` | git tags | `prev..tag`, or `tag` when there is no previous tag | none (reads git) | yes (git only) |
| `list-prs --repo O/N --range R` | git log | merged PR numbers, sorted `-n -u`, one per line | one `gh api commits/{sha}/pulls` per commit, via `retry_cmd` | no |
| `fetch-pr-details --repo O/N` | PR numbers on stdin | JSON array of `pullRequest` objects (shape in 3.4) | one `gh api graphql` per PR, via `retry_cmd` | no |
| `build-credits --repo O/N [--exclude L1,L2]` | details JSON on stdin | credit-records JSON with `first_time:false` (3.5). `--exclude` defaults to `$CREDIT_EXCLUDE_LOGINS`. | none (jq only) | **yes** |
| `mark-first-timers --repo O/N --tag vX.Y.Z` | credit records on stdin | the same records with `first_time` set (3.5a) | one `gh api search/issues` per person who authored a PR in the release, via `retry_cmd` | no |
| `render-section` | credit records on stdin | the marker-delimited block (3.6) | none | **yes** |
| `apply-section --body-file B --section-file S --mode add\|replace` | files | the new body on stdout; exit 0 changed, exit 3 unchanged (already credited) | none | **yes** |
| `run --repo O/N --tag vX.Y.Z --mode dry-run\|add\|replace` | flags | log lines; in `dry-run` the section goes to stdout and `$GITHUB_STEP_SUMMARY` | in `add`/`replace`, `gh release view` and `gh release edit` | no (orchestrates) |

The work is split this way so the logic that decides who is credited (`build-credits`, `render-section`, `apply-section`) is pure jq/bash and is tested with fixtures. The I/O subcommands are thin and tested with `gh` stubs.

**`run` flow:**

**Release lookup** is a helper shared by `precheck` and `run`. It calls `gh release view "$TAG" --repo "$REPO" --json isDraft,body` and returns one of three states:

| State | When | What happens |
| --- | --- | --- |
| **missing** | `gh` fails with HTTP 404 / "release not found". This also covers a draft whose tag ref does not exist yet: GitHub can return 404 for that rather than `isDraft:true`. | Not retried. `--on-missing skip` logs `release not found or still a draft; it will be credited once published` and exits 0. `--on-missing fail` exits 1. |
| **draft** | `isDraft:true` | skip with exit 0 |
| **published** | otherwise | `precheck` prints `needed=false` in `add` mode when the body already holds a credit block (3.6 detection); otherwise `needed=true` |

Every other `gh` failure is retried through `retry_cmd`, and exits 1 after the last retry.

**`run` flow:**

1. Release lookup again (the state may have changed since `precheck`). Missing or draft → skip, exit 0. In `add` mode, already credited → exit 0.
2. `commit-range` → `list-prs` → `fetch-pr-details` → `build-credits` → `mark-first-timers` → `render-section`.
3. In `dry-run`, print the section to stdout and `$GITHUB_STEP_SUMMARY`, then exit 0. The summary also gets a **gating diagnostics** table: every login seen, its `authorAssociation`, its GitHub type, and the decision (credited, gated, excluded or bot). The table appears only in the Actions summary, never in the release, and it is what the Phase 4 token check reads.
4. Otherwise, apply the section with `apply-section` to the body read in step 1, as a check (exit 3 → "unchanged", exit 0).
5. **Re-check right before the write (B2).** Fetch the release body once more and run `apply-section` again on that fresh body. In `add` mode, exit 3 (markers now present) means another run won the race: log `already credited by a concurrent run` and exit 0 without writing. In `replace` mode, the fresh body is the one rewritten. Then write the result to a temp file and run `gh release edit "$TAG" --repo "$REPO" --notes-file <file>`, which changes only the notes (R10). A small race remains between this fetch and the edit. It is accepted: the worst case is two identical blocks in one body, and the next `add` run detects that as duplicate markers and refuses it (3.6).

**Test seams (env):**

- `CREDIT_RETRY_ATTEMPTS` (default 4)
- `CREDIT_RETRY_DELAY` (default 15 s, doubled on each attempt; tests set it to 0)
- `CREDIT_MAX_BODY` (default 125000)

**Retries:** `retry_cmd` wraps each `gh` call and retries any non-zero exit, which covers 5xx, secondary rate limits and network errors. A permanent 404 on `commits/{sha}/pulls` cannot happen for a commit in the repo's history, so retrying every failure is acceptable there. The release lookup is the one exception: it handles 404 as **missing** (above).

### 3.4 GraphQL query (`fetch-pr-details`)

```graphql
query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      number
      merged
      authorAssociation
      author { login __typename }
      closingIssuesReferences(first: 25) {
        totalCount
        nodes {
          number
          authorAssociation
          author { login __typename }
          repository { nameWithOwner }
        }
      }
    }
  }
}
```

The call is `gh api graphql -f query="$Q" -F owner=… -F name=… -F number=N --jq '.data.repository.pullRequest'`. `-F` sends `number` as an Int. The script collects the objects into one array with `jq -s`.

**Pagination decision:** a fixed `first: 25` with no pagination loop. In this repo a PR closes one to three issues, and anything over about 10 would be unusual. If `totalCount > 25`, the script emits `::warning::PR #N closes more than 25 issues; only the first 25 are credited` and continues. A missed credit can be added with a `replace` dispatch after raising the limit, so a pagination loop is not worth the extra code.

### 3.5 Credit model (`build-credits`)

**Input:** the array of PR objects from 3.4. A `null` element is dropped with `::warning::a PR returned no data (deleted or transferred?); skipping`. That happens when a PR is deleted or transferred between `list-prs` and `fetch-pr-details`.

**Step 1: flatten into raw records.**

- One `author` record per PR: `{login, typename, assoc, role:"author", pr:N, closes:[issue numbers in this repo]}`.
- One `reporter` record per closing issue in this repo: `{login, typename, assoc, role:"reporter", issue:I, pr:N}`.
- Nodes from another repo are dropped (R7). PRs with `merged != true` are dropped, as a defense in depth behind `list-prs`.

**Step 2: discard ineligible records.**

| Rule | Record dropped when |
| --- | --- |
| Not human | `author == null`, or `typename != "User"` |
| Bad login | login does not match `^[A-Za-z0-9](-?[A-Za-z0-9]){0,38}$`, which is GitHub's login format. This also guarantees the markdown output cannot be injected into. A `::warning::` is logged. |

**Step 3: group by login, ignoring case.** The key is `ascii_downcase`, and the display name is the first casing seen.

**Step 4: the gated rule.** The **whole login** is dropped when either of these holds:

- **any** record for the login has `assoc ∈ {OWNER, MEMBER, COLLABORATOR}`, or
- the login is in the exclude list (`--exclude`, which defaults to `$CREDIT_EXCLUDE_LOGINS`; comma-separated; blanks and surrounding spaces ignored; case-insensitive).

This is the strictest reading of R4: a maintainer is never credited, even through an issue they filed before joining the org. The exclude list is a second gate (B3). It protects maintainers whose org membership is private, whom `GITHUB_TOKEN` may report as `CONTRIBUTOR`/`NONE` (2.3).

**Step 5: build one record per remaining person:**

```json
{
  "login": "PixelPusherDE",
  "first_time": false,
  "reported_and_fixed": [ { "issue": 2301, "prs": [2310] } ],
  "reported":           [ { "issue": 2329, "prs": [2338] } ],
  "contributed":        [ 2345 ]
}
```

| Field | Rule |
| --- | --- |
| `first_time` | always `false` from `build-credits`. `mark-first-timers` sets it (3.5a). |
| `reported_and_fixed` | Issues the person reported where at least one closing PR is also theirs. `prs` lists only the person's own closing PRs. |
| `reported` | Issues the person reported that only other people's PRs close. `prs` lists those PRs. |
| `contributed` | PRs the person authored that do not appear in their `reported_and_fixed` |

All arrays are sorted ascending and deduped, since one PR can be reached through several commits. `build-credits` sorts records by lowercased login. `render-section` then moves `first_time` people to the top (a stable sort), so the output is deterministic. An empty result is `[]`.

### 3.5a First-time contributor detection (`mark-first-timers`, B1)

`authorAssociation` cannot be used to detect first-timers, because by the time crediting runs it reads `CONTRIBUTOR` (2.3). First-timer status is decided from merged-PR history instead.

- **Who is checked:** only people with at least one PR in the release, meaning a non-empty `contributed` or `reported_and_fixed`. A person who only reported an issue has no merged PR, so they get no 🎉. Their report still earns a normal credit line.
- **Query**, once per checked person:

  ```bash
  gh api -X GET search/issues \
    -f q="repo:{owner}/{name} is:pr is:merged author:{login} merged:<={tag_date}" \
    -f per_page=100 --jq '{total: .total_count, prs: [.items[].number]}'
  ```

  `tag_date` is the tag's commit date in strict ISO-8601 UTC, from `git log -1 --format=%cI` normalized to `Z`. Bounding the search at the tag date keeps a backfill stable: PRs merged after the release do not change the answer.
- **Rule:** `first_time = (total <= |release_prs| and prs ⊆ release_prs)`, where `release_prs` is the person's own PRs in this release. In words: every merged PR they have up to this release is part of this release.
- **Why subset matching and not a date cutoff at the previous tag:** a PR merged into `development` before the previous tag was cut, but promoted only in this release, still counts as this release's.
- **First release ever (no previous tag):** no special case is needed, because the same rule applies.
- **Search indexing lag:** the search index can lag by a few minutes. A PR missing from the index only makes `prs` smaller, so lag can only add a 🎉 for a just-merged PR that belongs to this release anyway. It cannot remove one wrongly.

### 3.5b Exclude list

`CREDIT_EXCLUDE_LOGINS` is a repository variable, read in the workflow as `vars.CREDIT_EXCLUDE_LOGINS`. Example value: `Wikid82,other-maintainer`. Phase 4 step 2.6 decides whether it is required. Either way, documenting how to set it is part of Commit 4.

### 3.6 Rendering and idempotency

**Markers.** The block always sits between two hidden HTML comments. They do not render on GitHub.

```markdown
<!-- credit-contributors:start -->
## 🙏 Thanks

- 🎉 @newuser — first-ever contribution to Charon! Thanks for #2345
- @PixelPusherDE reported #2329, fixed in this release (#2338)
- @someuser reported and fixed #2301 (#2310)
- @otheruser contributed #2350
<!-- credit-contributors:end -->
```

**Line rules (one line per person, R5):**

| Person | Line |
| --- | --- |
| `first_time` | `- 🎉 @L — first-ever contribution to Charon! Thanks for #a, #b` (every issue and PR in their record, ascending) |
| otherwise | `- @L` plus a space, then the clauses below that apply, joined by a semicolon and a space |

The clauses, in this order:

1. For each `reported_and_fixed` entry: `reported and fixed #I (#P[, #P2])`
2. For each `reported` entry: `reported #I, fixed in this release (#P[, #P2])`
3. If `contributed` is non-empty: `contributed #P1, #P2`

Examples:

- `- @a reported #10, fixed in this release (#12); contributed #15`
- `- @b reported and fixed #20 (#21); reported #22, fixed in this release (#23)`

**Empty result (R6).** The output is only the two markers, with nothing between them. The heading is never rendered. The markers still record that the release was checked, so later automatic triggers stop after one API call (3.3 step 2) instead of repeating about 200 lookups on every push to `main`.

**Placement.** The block is appended after the existing body, separated by one blank line. `apply-section` trims trailing whitespace from the body first.

**Detection and modes (`apply-section`):**

| Body state | `add` | `replace` |
| --- | --- | --- |
| No markers, no `## 🙏 Thanks` heading | append (exit 0) | append (exit 0) |
| One complete start…end pair | unchanged (exit 3) | replace the text between and including the markers (exit 0) |
| No markers, but a `## 🙏 Thanks` heading present (hand-written) | unchanged (exit 3, warning) | **refuse** (exit 1): "hand-written Thanks section found; remove it or add the markers, then re-run" |
| Start without end, end without start, or more than one pair | **refuse** (exit 1) | **refuse** (exit 1) |
| New body longer than `CREDIT_MAX_BODY` | — | **refuse** (exit 1) |

### 3.7 Guards

1. **`scripts/tests/workflow-run-expressions.bats`:** add the test `credit-contributors.yml has no expression inside any run block`.
2. **AG1 guard,** a new test in `scripts/tests/credit-contributors.bats`. It fails if `credit-contributors` or `credit_contributors` appears anywhere under `backend/`, `frontend/src/`, `scripts/generate-changelog.sh` or `scripts/ci/check-changelog-data.sh`. It also asserts that `credit-contributors.sh` contains no reference to `changelog.json`. It is cheap, and it puts the privacy principle into a test that a future contributor would trip over.
3. **AG1 guard, release-body leak** (same bats file). A more likely future leak is the app reading the GitHub release body itself. Today `backend/internal/services/update_service.go` fetches `releases/latest` and decodes only `tag_name` and `html_url`. The test fails if any non-test Go file under `backend/` that contains `api.github.com` also contains a `json:"body` struct tag. Today the only such file is `update_service.go`, and it passes.

### 3.8 Data flow

```text
 push to main ─► release-please run ─► (release-assets publish, GITHUB_TOKEN) ─► release is public
                         │ completed                                   (no `release` event: F2)
                         ▼
 person publishes ──► credit-contributors.yml ◄── workflow_dispatch (version, mode)
 a draft (release)          │
                            ▼
        [shallow checkout] resolve-target ─► tag + mode + on_missing   (empty tag ⇒ job ends, success)
                            ▼
                    precheck: gh release view ─ 404/draft? ─► skip (or fail for dispatch)
                            │ add & markers present? ─► needed=false (1 API call, no history fetch)
                            ▼ needed=true
        [full checkout] git tag/log ─► commit-range ─► list-prs (REST per sha, merged only, dedupe)
                            ▼
                    fetch-pr-details (GraphQL per PR)
                            ▼
                    build-credits (pure jq: drop null/bots, gate + exclude list, merge, dedupe)
                            ▼
                    mark-first-timers (search: merged PRs up to tag date ⊆ this release?)
                            ▼
                    render-section ─► re-fetch body ─► apply-section ─► gh release edit --notes-file
                                     (re-check markers)                  (body only; never assets/tag/flags)

 backend/internal/changelog, generate-changelog.sh, the What's New modal:  NOT CONNECTED (AG1)
```

### 3.9 Error handling and edge cases

| Case | Behavior |
| --- | --- |
| First tag ever (no previous `v*` tag) | range = `tag`, the same as `generate-changelog.sh` |
| Tag missing from the local clone | `commit-range` fails (exit 1) and the body is untouched |
| Release still a draft when triggered, whether returned as `isDraft:true` or as a 404 | automatic triggers skip with exit 0, and the release is credited when it is published. A dispatch exits 1 ("release not found or still a draft"). |
| A PR deleted or transferred between `list-prs` and `fetch-pr-details` (`null` in the details array) | skipped with a warning |
| Maintainer with private org membership is seen as `NONE`/`CONTRIBUTOR` under `GITHUB_TOKEN` | dropped by `CREDIT_EXCLUDE_LOGINS` (3.5b) |
| `Release Assets` recovery dispatch publishes a non-latest version | `workflow_run` credits `releases/latest`; credit the older version with a manual dispatch |
| Backfill dispatch pending while automatic runs fire | different concurrency groups (`v0.50.0` vs `latest`), so the dispatch is never replaced |
| Outside contributor with earlier merged PRs | no 🎉; normal line |
| Reporter-only person, including one who has never contributed | no 🎉 (no merged PR); normal `reported` line |
| `workflow_run` with no published release yet | `tag=` and the job succeeds as a no-op |
| Commit with no merged PR (a direct push to `development`/`main`) | contributes nothing |
| Same PR reached through many commits | deduped in `list-prs` |
| PR closes an issue in another repo | issue skipped (R7) |
| Deleted ("ghost") user, a `Bot`, a `Mannequin` | dropped (not a `User`) |
| Person is both reporter and author on the same issue/PR | one line, `reported and fixed` |
| Person appears in several PRs or issues | one line with combined clauses |
| Person gated on any item | dropped entirely |
| Login casing differs between items | merged under one lowercased key |
| Maintainer-only release | markers only, no visible heading |
| GraphQL or REST error or rate limit after retries | exit 1, no edit, red run; re-dispatch `add` later |
| Two runs target the same tag from different groups (a `latest` run and a dispatch, or a `release` event and a `latest` run) | the body is re-fetched and the markers re-checked right before the write. In `add` mode the loser exits 0 as "already credited by a concurrent run". The tiny remaining window would at worst leave duplicate markers, which every later run refuses loudly (3.6). |
| Hand-edited Thanks section | `add` leaves it alone. `replace` refuses until the maintainer resolves it. |

---

## 4. Implementation Plan

### Phase 1: Playwright tests

**Not applicable.** There is no UI, no API, and no container change. The behavior spec is the bats suite (Phase 2), written test-first.

### Phase 2: Script and tests (Commits 1–2)

**`scripts/ci/lib/cli-common.sh`** (new, sourced, defines functions only). It is extracted from `release-assets.sh`:

- `parse_flags <allowed…> -- "$@"` → fills `FLAGS`
- `die_usage <msg>` (exit 2) and `fail <msg>` (exit 1), both prefixed with `${CLI_NAME}:` and a space
- `retry_cmd --attempts N --delay S [--backoff] -- <cmd…>`. `--backoff` doubles the delay on each attempt and is used by the credit script. `release-assets.sh`'s existing `retry` subcommand becomes a thin wrapper, so its behavior and tests do not change.

**`scripts/tests/helpers/credit_contributors_fixture.bash`** (new) builds fixture JSON:

- `pr_json <number> <login> <typename> <assoc> [issue specs…]`, where an issue spec is `number:login:typename:assoc[:owner/name]`
- `details_json <pr_json…>` wraps PR objects in an array

**`scripts/tests/credit-contributors.bats`** (new). The setup copies the stub pattern from `release-assets.bats` (`stub_bin`, a `calls` log, `PATH` prepend, zero-delay seams). Git-range tests build a temporary repo, as `generate-changelog.bats` does.

| Area | Tests |
| --- | --- |
| `resolve-target` | release tag passthrough; bad tag → 2; `workflow_run` uses `releases/latest`; a 404 latest → empty tag, exit 0; dispatch normalizes `X.Y.Z` → `vX.Y.Z`; bad version → 2; `add`/`replace` from a non-main ref → 2; `dry-run` from a branch → ok; unknown event or mode → 2 |
| `commit-range` | previous tag found with semver sort (`v0.9.0` < `v0.10.0`); first tag → bare tag; unknown tag → 1 |
| `list-prs` | merged-only filter (a stub returns one merged and one unmerged PR); dedupe across commits; merge commits excluded (`--no-merges`); a `gh` failure retried and then exit 1 |
| `fetch-pr-details` | passes `-F number` and the owner/name split; collects into an array; `totalCount > 25` emits a warning |
| `build-credits` | MEMBER author and NONE reporter → only the reporter (the live #2338/#2329 case); OWNER and COLLABORATOR gated; CONTRIBUTOR, FIRST_TIMER, FIRST_TIME_CONTRIBUTOR and NONE credited, all with `first_time:false`; `Bot`, `Mannequin` and null author dropped; a `[bot]` login suffix dropped; cross-repo issue skipped; reporter and author of the same issue → `reported_and_fixed`; a login gated on one item and eligible on another → dropped; case-insensitive merge; unmerged PR dropped; a `null` element in the details array → skipped with a warning, the rest still processed; deterministic sort; empty → `[]` |
| exclude list | a login listed in `CREDIT_EXCLUDE_LOGINS` (or `--exclude`) is dropped even when its association is `NONE`/`CONTRIBUTOR`; matching ignores case and spaces (`" wikid82 ,x"`); an empty or unset value excludes nobody |
| `mark-first-timers` | gets the tag date from git and passes `merged:<=<ISO date>Z` plus `author:` in the search query (asserted in the stub call log); every returned PR inside the release → `true`; one PR outside the release → `false`; `total_count` above the release count (more than 100 items) → `false`; reporter-only person → not queried, `false`; `FIRST_TIME_CONTRIBUTOR` association alone → stays `false` (history decides, not the association); search failure retried, then exit 1 |
| `render-section` | each line format in 3.6; multi-clause join; first-timer refs; first-timers sorted to the top with a stable login order; empty → markers only, no heading; output starts and ends with the markers |
| `precheck` | published without markers → `needed=true`; published with markers in `add` → `needed=false`; with markers in `replace` → `needed=true`; `isDraft:true` → `needed=false`; 404 with `--on-missing skip` → `needed=false`, exit 0, not retried; 404 with `--on-missing fail` → exit 1; other errors retried |
| `apply-section` | append with no markers; `add` with markers → exit 3; `replace` swaps only the block and keeps text before and after; hand-written heading (`add` → 3, `replace` → 1); unbalanced or duplicate markers → 1; size cap → 1; trailing whitespace trimmed |
| `run` | draft or 404 → skip, no `edit` call; `add` with markers → exactly one `gh` call; `dry-run` writes the step summary, including the gating-diagnostics table, and never calls `release edit`; a full happy path calls `gh release edit --notes-file` once with the expected body; **race:** a stub returns a body without markers on the first view and with markers on the pre-write view → `add` exits 0 with no `release edit` call, while `replace` rewrites using the second body; any lookup failure → no `release edit` call |
| AG1 guards | 3.7 items 2 and 3, including a fixture check that a Go file containing both `api.github.com` and `json:"body"` fails the extractor |
| lib | `cli-common.sh` `parse_flags` and `retry_cmd` unit tests (unknown, repeated and value-less flags; backoff; attempt count) |

**`quality-checks.yml`**, job "Cosign CI helper (shell + bats)": add `scripts/ci/credit-contributors.sh` and `scripts/ci/lib/cli-common.sh` to the shellcheck list, and add `scripts/tests/credit-contributors.bats` to the bats list.

### Phase 3: Workflow (Commit 3)

`.github/workflows/credit-contributors.yml` exactly as in 3.1, plus the `workflow-run-expressions.bats` test.

### Phase 4: Integration and validation

The workflow cannot run from a PR: `workflow_run` and `release` use the default-branch file, and `workflow_dispatch` must exist on `main`. Validation therefore has two parts:

1. **Before merge, local and read-only.** With a maintainer's `gh` auth, from the branch:
   - `scripts/ci/credit-contributors.sh run --repo StyxWorks/charon --tag v0.54.0 --mode dry-run` and two other historical tags. Check the rendered section by hand against the PRs and issues in each range.
   - At least one range must contain a known outside reporter (for example the range that will hold #2338/#2329 once it is released, or an earlier one found while testing). At least one range must be maintainer-only, to confirm the markers-only output.
   - **First-timer rule against real history (B1).** Research (2026-12-18, `search/issues … is:pr is:merged`, excluding the maintainer and app accounts) found **no merged PR by an outside human** in this repo yet. The only non-maintainer merged PRs are #1682 and #1684 by `stepsecurity-app[bot]`, which the bot filter drops. So no real first-timer exists to render end to end, and the rule is checked at the query level:
     - Positive case: run the 3.5a search with `author:app/stepsecurity-app` and `merged:<=` the date of the first tag that contains #1684. Confirm the returned set is `{1682, 1684}`, so the subset rule yields `true` for a release containing both, and `false` for the release containing only #1682 if they shipped in different releases.
     - Negative case: `author:Wikid82` at the same tag returns many PRs outside the release, so the rule yields `false`.

     Record both outputs in the PR description. The first real outside PR merged later is checked by hand when its release is credited (Phase 4, step 2.7).
   - **This local run cannot validate gating (B3).** It runs under the maintainer's `gh` auth, which can see private org membership. The gating check under the workflow's token is post-merge step 2.6.
2. **After the change reaches `main`.**
   1. Dispatch `mode=dry-run` for the latest release and confirm the step summary.
   2. Dispatch `mode=add` against the latest release. This confirms the edit works on an immutable release (F5) and that the markers render invisibly.
   3. Re-dispatch `mode=add` and confirm it does nothing.
   4. Dispatch `mode=replace` and confirm the block is rewritten in place.
   5. Confirm the next `release-please` completion produces a no-op run. Its log should show `needed=false`, and the full-history checkout step should be skipped.
   6. **Gating under `GITHUB_TOKEN` (B3).** With `CREDIT_EXCLUDE_LOGINS` **unset**, dispatch `mode=dry-run` for a release whose range includes PRs or issues authored by the maintainer (`Wikid82`), which is any recent release. In the gating-diagnostics table, confirm `Wikid82` shows `MEMBER` or `OWNER` and `gated`.
      - If it shows anything else, `GITHUB_TOKEN` cannot see the membership. Set the repo variable `CREDIT_EXCLUDE_LOGINS` to every maintainer login (at minimum `Wikid82`), re-run the dry-run, and confirm the result is `excluded`.
      - Either way, record the outcome in the PR thread. The maintainer may also make org membership public, which fixes the root cause.
      - Repeat this check whenever someone joins the org.
   7. **First real 🎉.** When the first outside PR ships, check the rendered line by hand against the author's merged-PR history before closing out any follow-up.

### Phase 5: Documentation (Commit 4)

- **`ARCHITECTURE.md` "Release Workflow":** add step 5. `credit-contributors.yml` runs after the release is public, triggered by `workflow_run` on `release-please`/`Release Assets` or by a person publishing. It appends a marker-delimited Thanks section to the GitHub release notes, crediting non-maintainer issue reporters and PR authors.
- **`ARCHITECTURE.md` "Changelog Subsystem":** one sentence stating that the in-app data holds commit subjects only, never contributor identities, and that GitHub identities appear only in GitHub release notes (AG1).
- **`VERSION.md`:** a few lines in the release walkthrough covering:
  - the Thanks section;
  - backfilling with a dispatch (`mode=add`/`replace`), including for a non-latest version published by a `Release Assets` recovery run;
  - the optional `CREDIT_EXCLUDE_LOGINS` repository variable, and when to update it (someone joins the org).
- No `docs/features.md` entry (NG4). No `docs-site` nav change, because neither file is part of the docs site.

---

## 5. Priorities & Ordering

- **No user-submitted issue drives this work.** It is a maintainer-requested community courtesy.
- **No known findings or bugs compete with it.** Research found no defects in the files it touches.
- The one notable research result is F2/F3: the decided `release: published` trigger would never fire on the automated path. This is not a bug in existing code. It is folded into this design as the additive `workflow_run` trigger, so nothing is filed.
- Order inside the PR: the refactor first (no behavior change, covered by the existing tests), then the tested script, then the workflow that calls it, then docs.
- Any out-of-scope finding made during implementation is filed as an issue under CLAUDE.md "Findings Triage", not absorbed into this PR.

---

## 6. Commit Slicing Strategy

**Decision:** one PR with ordered logical commits (one feature = one PR). The work is medium-sized CI work that adds a new write-capable workflow, so it goes on a dedicated branch `chore/credit-contributors` with a PR into `development`, not a direct commit. It reaches `main` through the normal weekly promotion, which is a merge commit.

**Prefix:** every code commit uses **`chore(ci):`**. This is CI-only tooling that never ships in the container, so it must not cut a release or start a Docker build. The docs commit uses `docs:`. No commit message or PR body carries a session link or ID.

| # | Commit | Scope and files | Depends on | Validation gate |
| --- | --- | --- | --- | --- |
| 1 | `chore(ci): extract shared flag parsing and retry helpers` | **New:** `scripts/ci/lib/cli-common.sh`. **Modified:** `scripts/ci/release-assets.sh` (sources the lib, removes the local copies, keeps the `retry` subcommand as a wrapper). **New:** lib tests, either in a new `scripts/tests/cli-common.bats` or added to `release-assets.bats` (implementer's choice; if a new file, also add it to the quality-checks bats list). | — | `bats scripts/tests/release-assets.bats` stays green and unchanged; `shellcheck --severity=error` passes on both scripts; no behavior change |
| 2 | `chore(ci): add contributor credit script with tests` | **New:** `scripts/ci/credit-contributors.sh` (all subcommands, including `precheck` and `mark-first-timers`), `scripts/tests/credit-contributors.bats` (including both AG1 guards), `scripts/tests/helpers/credit_contributors_fixture.bash`. **Modified:** `.github/workflows/quality-checks.yml` (shellcheck and bats lists). | 1 | `bats scripts/tests/credit-contributors.bats` green; shellcheck clean; local read-only dry-run (Phase 4 step 1) against three historical tags, plus the query-level first-timer check, with outputs pasted in the PR description |
| 3 | `chore(ci): credit outside contributors in release notes` | **New:** `.github/workflows/credit-contributors.yml` (target-keyed concurrency, two-stage checkout, `vars.CREDIT_EXCLUDE_LOGINS`). **Modified:** `scripts/tests/workflow-run-expressions.bats` (new per-file test). | 2 | `bats scripts/tests/workflow-run-expressions.bats` green; actionlint passes (lefthook); permissions reviewed against 2.3 |
| 4 | `docs: describe release-note contributor credits` | **Modified:** `ARCHITECTURE.md` ("Release Workflow" step and Changelog Subsystem sentence), `VERSION.md`. | 3 | markdownlint passes (lefthook) |

**Example commit body (Commit 3):**

```text
chore(ci): credit outside contributors in release notes

Adds a standalone Credit Contributors workflow that appends a
"Thanks" section to each published GitHub release, crediting issue
reporters and PR authors who are not owners, members or collaborators.
It runs after the release is public (workflow_run on release-please
and Release Assets, plus release: published for drafts a person
publishes), never touches assets, and never feeds the in-app What's
New changelog.
```

**Rollback and contingency (whole PR):**

- **Rolling back** means reverting the PR's merge commit, or only Commit 3 to stop the workflow while keeping the tested script. Commit 1 is a pure refactor and can stay.
- **Release bodies** already edited keep their block. Remove a block by hand-editing the release; the markers make it easy to find.
- **To pause** without a code change, disable the workflow in the Actions UI.
- **No release, asset, signature, image or in-app data depends on this workflow,** so a rollback has no blast radius beyond the text of the release notes.

---

## 7. Rationale Notes

### 7.1 Why `chore(ci)` rather than `feat(ci)`

`feat(ci)` was considered and rejected. `scripts/generate-changelog.sh` puts `ci`-scoped `feat`/`fix` commits in its `other` bucket (F12), so `feat(ci)` gains no What's New visibility over `chore(ci)`. It would only add the risk of a release-please minor bump for a change that does not touch the shipped software. `chore(ci)` matches the CLAUDE.md rule that CI-only changes skip builds and releases.

### 7.2 Why hidden markers rather than the visible heading

- Markers give `replace` an exact span to rewrite.
- Markers record "checked, nothing to credit" without showing an empty heading (R6), which keeps the per-push no-op to one API call.
- Markers tell this tool's block apart from a section a maintainer wrote by hand.

The visible heading is still checked as a safety net in `add` mode.

### 7.3 Why gating applies to the whole login

Dropping a login completely when any of its items is gated is the strictest privacy reading. It guarantees that maintainers, and anyone who later joined the org, are never named. The user explicitly asked to skip them.

---

## 8. Risks and Mitigations

| Risk | Likelihood | Mitigation |
| --- | --- | --- |
| Editing the notes of an immutable release is rejected | Low (GitHub documents notes as editable) | Confirmed in Phase 4 step 2.2. If it is rejected, the workflow fails visibly and touches nothing else. Fall back to crediting while the release is still a draft, which would need a new decision with the user. |
| A very large release (more than about 900 commits) exhausts the 1,000/hour REST budget | Low (largest recent range is 232) | Retries with backoff; failure leaves no partial edit; re-dispatch the next hour. Future option if needed: batch `associatedPullRequests` lookups through GraphQL aliases, 50 commits per query. |
| `commits/{sha}/pulls` returns unexpected PRs (promotion, propagation) | Certain | Merged-only filter. Bot and gated authors are dropped. Issues those PRs close are genuinely in the release. |
| `authorAssociation` changes over time | Medium | Changes only move people toward gated, which is safe. Backfills reflect current status, as documented. First-timer status does not depend on this field (3.5a). |
| `GITHUB_TOKEN` cannot see private org membership, so a maintainer reads as `NONE`/`CONTRIBUTOR` | Medium (StyxWorks has one member today) | The `CREDIT_EXCLUDE_LOGINS` second gate; the mandatory post-merge check under the workflow's own token (Phase 4 step 2.6); a repeat of that check whenever the org gains a member; optionally, public membership. |
| A backfill dispatch is replaced by an automatic run | Eliminated | Concurrency groups are keyed by target (3.1). |
| Two runs write to the same tag at once | Low | Re-fetch and re-check right before the write. The leftover window at worst produces duplicate markers, which later runs refuse loudly. |
| Search API index lag or the 30/min limit affects first-timer detection | Low | One query per credited PR author, run through `retry_cmd`. Lag can only add a 🎉 for a PR inside this release (3.5a). |
| First-timer logic not yet seen end to end on a real outside PR | Certain today (none exist yet) | Unit tests plus the query-level check against #1682/#1684. A manual check on the first real outside PR (Phase 4 step 2.7). |
| Someone later wires credits into the in-app changelog, or has the app read the release body | Low | AG1 is stated here, in the script header and in ARCHITECTURE.md, and enforced by two bats guards: no feature references in app code, and no `json:"body"` in backend GitHub API clients (3.7). |
| The `workflow_run` trigger fires on every push to `main` | Certain | The job-level `if:` drops schedule and PR runs. Already-credited releases exit after one API call. |
| Markdown injection through a login | Very low | Strict login regex. Only logins and numbers are rendered; no titles or free text. |

---

## 9. Acceptance Criteria

1. `scripts/tests/credit-contributors.bats`, `release-assets.bats` (unchanged behavior) and `workflow-run-expressions.bats` pass in `quality-checks.yml`. shellcheck and actionlint are clean.
2. A local dry-run against three historical tags renders correct sections, and a maintainer-only range renders markers only. Outputs are attached to the PR.
3. After the change reaches `main`:
   - `dry-run`, `add`, a repeated `add` and `replace` dispatches behave as in 3.6.
   - The latest release shows a correct `## 🙏 Thanks` section, or no visible section if every contributor was a maintainer.
   - The release's assets, tag, title and latest flag are unchanged.
   - The gating check under `GITHUB_TOKEN` (Phase 4 step 2.6) shows the maintainer `gated` or `excluded`, and its outcome is recorded.
4. The next automated release is credited with no human step. The runs that follow on `main` are one-call no-ops that skip the full-history checkout.
5. No file under `backend/`, `frontend/`, `scripts/generate-changelog.sh` or `scripts/ci/check-changelog-data.sh` changes, and both AG1 guards pass. The query-level first-timer check (Phase 4 step 1) is recorded in the PR.
6. All commits use `chore(ci):` (code) or `docs:` (docs). None cuts a release or starts a Docker build.
7. The Definition of Done items that apply to a shell and CI-only change are met: bats suites, shellcheck, lefthook. Playwright, Go/frontend coverage, GORM and Trivy are not applicable because there is no application code change. CodeQL still runs in CI on the PR.
