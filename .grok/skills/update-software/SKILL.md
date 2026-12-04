---
name: update-software
description: >
  Manual-only workflow for updating the Grok Build, Codex, Cursor CLI,
  Claude Code CLI, Google Cloud CLI (gcloud), GitHub CLI (gh), kubectl,
  Dagger CLI, Terraform (`terraform`), Playwright (`playwright`),
  herdr (`herdr`), herdr-core (`herdr-core`), or Stripe CLI (`stripe`) release pin in this repo.
  Use only when the user runs /update-software or asks to run the
  update-software skill; it checks
  for a clean Git worktree, runs the matching ./scripts/update-*.sh, and
  opens one pull request if dev.Dockerfile changes, no matter how many
  packages were updated.
disable-model-invocation: true
argument-hint: "PACKAGE[@VERSION]..."
metadata:
  short-description: "Update a software pin and open a PR"
---

Read `.codex/skills/update-software/SKILL.md` and follow it exactly.

Treat `$ARGUMENTS` as every package to update. Each argument is `PACKAGE` or `PACKAGE@VERSION`. A single package may also be `PACKAGE VERSION`. Pass them all to one runner invocation so one pull request is opened.
