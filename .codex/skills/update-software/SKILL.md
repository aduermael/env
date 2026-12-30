---
name: update-software
description: Manual-only workflow for updating the Grok Build, Codex, Cursor CLI, Claude Code CLI, Google Cloud CLI (gcloud), GitHub CLI (gh), kubectl, Dagger CLI, Terraform, Playwright, or Stripe CLI release pin in this repo. Use only when the user explicitly invokes $update-software or asks to run the update-software skill; it discards outstanding Git worktree changes, runs the matching ./scripts/update-*.sh, and opens one pull request if dev.Dockerfile changes, no matter how many packages were updated.
---

# Update software pins

Use this skill only when explicitly invoked. Its purpose is to run this repo's pin updaters and open one pull request for any resulting `dev.Dockerfile` version/checksum change.

Supported `PACKAGE` values:

- `grok` — `./scripts/update-grok.sh` (without a release argument, tracks the package's NPM `alpha` dist-tag)
- `codex` — `./scripts/update-codex.sh`
- `cursor` — `./scripts/update-cursor.sh`
- `gcloud-cli` — `./scripts/update-gcloud-cli.sh`
- `kubectl` — `./scripts/update-kubectl.sh`
- `dagger` — `./scripts/update-dagger.sh` (without a release argument, stays on `v1.0.0-beta.28` until a stable v1 release exists, then tracks the newest stable v1 release)
- `terraform` — `./scripts/update-terraform.sh` (without a release argument, tracks the newest stable HashiCorp Terraform release)
- `claude` — `./scripts/update-claude.sh` (without a release argument, tracks the `@anthropic-ai/claude-code` NPM `latest` dist-tag)
- `playwright` — `./scripts/update-playwright.sh` (without a release argument, tracks the `playwright` NPM `latest` dist-tag; the image installs that release's Chromium and WebKit system libraries)
- `gh` — `./scripts/update-gh.sh` (without a release argument, tracks the newest stable GitHub CLI release)
- `stripe` — `./scripts/update-stripe.sh` (without a release argument, tracks the newest stable Stripe CLI release)

## Workflow

Run the bundled runner once from anywhere inside the target Git repository. Pass every package the user asked to update in that single invocation. Do not run the runner once per package. The runner opens one pull request for every pin that changed.

```bash
./.codex/skills/update-software/scripts/update-software-pr.sh grok codex cursor gcloud-cli kubectl terraform claude playwright gh stripe
```

A specific release uses `PACKAGE@VERSION` inside a batch. For a single package, `PACKAGE VERSION` still works:

```bash
./.codex/skills/update-software/scripts/update-software-pr.sh grok@0.2.82 codex@rust-v0.142.2
./.codex/skills/update-software/scripts/update-software-pr.sh grok 0.2.82
./.codex/skills/update-software/scripts/update-software-pr.sh codex rust-v0.142.2
./.codex/skills/update-software/scripts/update-software-pr.sh cursor 2026.07.16-899851b
./.codex/skills/update-software/scripts/update-software-pr.sh gcloud-cli 581.0.0
./.codex/skills/update-software/scripts/update-software-pr.sh kubectl v1.37.0
./.codex/skills/update-software/scripts/update-software-pr.sh dagger v1.0.0-beta.15
./.codex/skills/update-software/scripts/update-software-pr.sh terraform 1.16.5
./.codex/skills/update-software/scripts/update-software-pr.sh claude 2.1.238
./.codex/skills/update-software/scripts/update-software-pr.sh playwright 1.58.2
./.codex/skills/update-software/scripts/update-software-pr.sh gh 2.98.0
./.codex/skills/update-software/scripts/update-software-pr.sh stripe 1.55.20
```

The runner enforces the required behavior:

- Discard outstanding worktree changes (uncommitted, staged, and untracked files) before fetching `origin/main`.
- Fetch `origin/main`.
- Run every requested `./scripts/update-*.sh` in one temporary worktree based on `origin/main`.
- Stop without a commit or PR when `dev.Dockerfile` is unchanged.
- Fail if an updater changes anything other than `dev.Dockerfile`, and do not open a PR if any updater fails.
- Create one fresh branch from `origin/main`, commit `dev.Dockerfile` once, push it to `origin`, and open one GitHub PR with `gh pr create`.

## Reporting

After the runner exits, report:

- The discarded paths, when the runner prints `discarded outstanding changes:`.
- "No update detected" when no Dockerfile change was produced. In a batch, also name each package that was already current.
- The one branch name, commit SHA, and PR URL when a PR was opened.

Do not hand-roll the GitHub PR workflow unless the bundled runner is missing or broken; if that happens, repair the runner first when feasible.
