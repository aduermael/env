---
name: update-software
description: Manual-only workflow for updating the Grok Build, Codex, Cursor CLI, Claude Code CLI, Google Cloud CLI (gcloud), GitHub CLI (gh), kubectl, Dagger CLI, Terraform, Playwright, herdr, herdr-core (hc), or Stripe CLI release pin in this repo. Use only when the user explicitly invokes $update-software or asks to run the update-software skill; it checks for a clean Git worktree, runs the matching ./scripts/update-*.sh, and opens a GitHub PR if dev.Dockerfile changes.
---

# Update software pins

Use this skill only when explicitly invoked. Its purpose is to run one of this repo's pin updaters and open a PR for any resulting `dev.Dockerfile` version/checksum change.

Supported `PACKAGE` values:

- `grok` — `./scripts/update-grok.sh` (without a release argument, tracks the package's NPM `alpha` dist-tag)
- `codex` — `./scripts/update-codex.sh`
- `cursor` — `./scripts/update-cursor.sh`
- `gcloud-cli` — `./scripts/update-gcloud-cli.sh`
- `kubectl` — `./scripts/update-kubectl.sh`
- `dagger` — `./scripts/update-dagger.sh` (without a release argument, tracks the newest `v1.0.0-beta.N` release)
- `terraform` — `./scripts/update-terraform.sh` (without a release argument, tracks the newest stable HashiCorp Terraform release)
- `claude` — `./scripts/update-claude.sh` (without a release argument, tracks the `@anthropic-ai/claude-code` NPM `latest` dist-tag)
- `playwright` — `./scripts/update-playwright.sh` (without a release argument, tracks the `playwright` NPM `latest` dist-tag; the image installs that release's Chromium and WebKit system libraries)
- `gh` — `./scripts/update-gh.sh` (without a release argument, tracks the newest stable GitHub CLI release)
- `herdr` — `./scripts/update-herdr.sh` (without a release argument, tracks the newest stable release published at herdr.dev)
- `herdr-core` — `./scripts/update-herdr-core.sh` (without a release argument, tracks the newest release published at releases.herdr.dev/core; `hc`, the server the Herdr desktop app talks to)
- `stripe` — `./scripts/update-stripe.sh` (without a release argument, tracks the newest stable Stripe CLI release)

## Workflow

Run the bundled runner from anywhere inside the target Git repository. Pass the package the user asked to update (once per package):

```bash
./.codex/skills/update-software/scripts/update-software-pr.sh grok
```

Pass one optional release argument only when the user requested a specific version:

```bash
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
./.codex/skills/update-software/scripts/update-software-pr.sh herdr 0.9.5
./.codex/skills/update-software/scripts/update-software-pr.sh herdr-core 0.1.18
./.codex/skills/update-software/scripts/update-software-pr.sh stripe 1.55.20
```

The runner enforces the required behavior:

- Fail immediately if the current worktree has uncommitted, staged, or untracked files.
- Fetch `origin/main`.
- Run that package's `./scripts/update-*.sh` in a temporary worktree based on `origin/main`.
- Stop without a commit or PR when `dev.Dockerfile` is unchanged.
- Fail if the updater changes anything other than `dev.Dockerfile`.
- Create a fresh branch from `origin/main`, commit `dev.Dockerfile`, push it to `origin`, and open a GitHub PR with `gh pr create`.

## Reporting

After the runner exits, report:

- Dirty-tree failure details, if it stopped before running the updater.
- "No update detected" when no Dockerfile change was produced.
- Branch name, commit SHA, and PR URL when a PR was opened.

Do not hand-roll the GitHub PR workflow unless the bundled runner is missing or broken; if that happens, repair the runner first when feasible.
