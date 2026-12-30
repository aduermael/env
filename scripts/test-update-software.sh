#!/usr/bin/env bash
# Fixture test for the unified update-software skill runner.
# Drives the shipped runner against a local git fixture for grok, codex,
# cursor, gcloud-cli, kubectl, dagger, claude, terraform, playwright, gh, and stripe: dirty worktree discard, matching updater dispatch,
# unchanged-Dockerfile no-update path, and one PR for a multi-package run.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
pr_runner="${repo_root}/.codex/skills/update-software/scripts/update-software-pr.sh"
packages=(grok codex cursor gcloud-cli kubectl dagger claude terraform playwright gh stripe)
tmpdir=""

die() {
    printf 'FAIL: %s\n' "$*" >&2
    exit 1
}

cleanup() {
    if [[ -n "${tmpdir}" && -d "${tmpdir}" ]]; then
        rm -rf "$tmpdir"
    fi
}
trap cleanup EXIT

require_command() {
    command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

write_stub_updater() {
    local dest="$1"
    local pkg="$2"
    local version_arg="$3"
    cat > "$dest" <<EOF
#!/usr/bin/env bash
set -euo pipefail
log="\${UPDATE_SOFTWARE_INVOCATION_LOG:?}"
printf '%s\\n' "update-${pkg}.sh" >> "\$log"
if [[ "\$#" -gt 0 ]]; then
    printf 'args:%s\\n' "\$*" >> "\$log"
fi
case ",\${UPDATE_SOFTWARE_MUTATE:-}," in
    *",${pkg},"*)
        sed -i 's/^ARG ${version_arg}=.*/ARG ${version_arg}=9.9.9/' dev.Dockerfile
        ;;
esac
EOF
    chmod +x "$dest"
}

version_arg_for() {
    case "$1" in
        grok) printf 'GROK_CLI_VERSION\n' ;;
        codex) printf 'CODEX_VERSION\n' ;;
        cursor) printf 'CURSOR_CLI_VERSION\n' ;;
        gcloud-cli) printf 'GCLOUD_CLI_VERSION\n' ;;
        kubectl) printf 'KUBECTL_VERSION\n' ;;
        dagger) printf 'DAGGER_CLI_VERSION\n' ;;
        claude) printf 'CLAUDE_CODE_VERSION\n' ;;
        terraform) printf 'TERRAFORM_VERSION\n' ;;
        playwright) printf 'PLAYWRIGHT_VERSION\n' ;;
        gh) printf 'GITHUB_CLI_VERSION\n' ;;
        stripe) printf 'STRIPE_CLI_VERSION\n' ;;
        *) die "no version ARG for ${1}" ;;
    esac
}

require_command git
require_command bash
require_command mktemp
require_command grep

[[ -f "$pr_runner" ]] || die "PR runner not found: $pr_runner"
[[ -x "$pr_runner" ]] || die "PR runner is not executable: $pr_runner"
bash -n "$pr_runner" || die "bash -n failed for update-software-pr.sh"

skill_codex="${repo_root}/.codex/skills/update-software/SKILL.md"
skill_grok="${repo_root}/.grok/skills/update-software/SKILL.md"
[[ -f "$skill_codex" ]] || die "codex skill not found: $skill_codex"
[[ -f "$skill_grok" ]] || die "grok skill not found: $skill_grok"
grep -Fq -- '- `terraform`' "$skill_codex" \
    || die "codex skill package list does not name terraform"
grep -Fq -- '- `playwright`' "$skill_codex" \
    || die "codex skill package list does not name playwright"
grep -Fq -- '- `gh`' "$skill_codex" \
    || die "codex skill package list does not name gh"
grep -Fq -- '- `stripe`' "$skill_codex" \
    || die "codex skill package list does not name stripe"
grep -Fq 'PACKAGE is one of: grok, codex, cursor, gcloud-cli, kubectl, dagger, claude, terraform, playwright, gh, stripe' "$pr_runner" \
    || die "runner usage text does not name terraform, playwright, gh, and stripe"
grep -Fq 'terraform' "$skill_grok" \
    || die "grok skill description does not name terraform"
grep -Fq 'playwright' "$skill_grok" \
    || die "grok skill description does not name playwright"
grep -Fq 'GitHub CLI (gh)' "$skill_grok" \
    || die "grok skill description does not name GitHub CLI"
grep -Fq 'Stripe CLI (`stripe`)' "$skill_grok" \
    || die "grok skill description does not name Stripe CLI"
grep -Fq 'one pull request' "$skill_codex" \
    || die "codex skill does not require one pull request"
grep -Fq 'Do not run the runner once per package' "$skill_codex" \
    || die "codex skill still tells the agent to run the runner once per package"
grep -Fq 'Discard outstanding worktree changes' "$skill_codex" \
    || die "codex skill does not discard outstanding worktree changes"
grep -Fq 'update-software-pr.sh grok codex cursor gcloud-cli kubectl dagger terraform claude playwright gh stripe' "$skill_codex" \
    || die "codex skill batch command skips dagger"
grep -Fq 'tracks the newest stable release' "$skill_codex" \
    || die "codex skill does not track the newest stable Dagger release"
grep -Fq 'newest stable v1' "$skill_codex" \
    && die "codex skill still special-cases a Dagger v1 line"
grep -Fq 'discards outstanding Git worktree changes' "$skill_grok" \
    || die "grok skill description does not discard outstanding worktree changes"
printf 'ok: skill package list names terraform, playwright, gh, and stripe\n'

tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/test-update-software.XXXXXX")"
fixture="${tmpdir}/repo"
origin="${tmpdir}/origin.git"
bin_dir="${tmpdir}/bin"
invocation_log="${tmpdir}/invocations.log"
gh_log="${tmpdir}/gh.log"

mkdir -p "$fixture/scripts" "$bin_dir"

cat > "${fixture}/dev.Dockerfile" <<'EOF'
ARG GROK_CLI_VERSION=0.0.0
ARG CODEX_VERSION=0.0.0
ARG CURSOR_CLI_VERSION=0.0.0
ARG GCLOUD_CLI_VERSION=0.0.0
ARG KUBECTL_VERSION=0.0.0
ARG DAGGER_CLI_VERSION=0.0.0
ARG CLAUDE_CODE_VERSION=0.0.0
ARG TERRAFORM_VERSION=0.0.0
ARG PLAYWRIGHT_VERSION=0.0.0
ARG GITHUB_CLI_VERSION=0.0.0
ARG STRIPE_CLI_VERSION=0.0.0
EOF

for pkg in "${packages[@]}"; do
    write_stub_updater "${fixture}/scripts/update-${pkg}.sh" "$pkg" "$(version_arg_for "$pkg")"
done

cat > "${bin_dir}/gh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${GH_INVOCATION_LOG:-}" ]]; then
    printf '%s\n' "$*" >> "$GH_INVOCATION_LOG"
fi
if [[ "${GH_ALLOW_PR_CREATE:-}" == 1 && "${1:-}" == "pr" && "${2:-}" == "create" ]]; then
    printf 'https://example.test/pull/1\n'
    exit 0
fi
printf 'error: unexpected gh invocation: %s\n' "$*" >&2
exit 1
EOF
chmod +x "${bin_dir}/gh"

git init -b main "$fixture" >/dev/null
git -C "$fixture" config user.email "update-software-test@example.com"
git -C "$fixture" config user.name "update-software-test"
git -C "$fixture" config commit.gpgsign false
git -C "$fixture" add dev.Dockerfile scripts
git -C "$fixture" commit -m "fixture pins" >/dev/null
git clone --bare "$fixture" "$origin" >/dev/null
git -C "$fixture" remote add origin "$origin"
git -C "$fixture" fetch origin main >/dev/null

export PATH="${bin_dir}:${PATH}"
export UPDATE_SOFTWARE_INVOCATION_LOG="$invocation_log"
export GH_INVOCATION_LOG="$gh_log"
export GIT_TERMINAL_PROMPT=0

run_runner() {
    local status=0
    local output=""
    set +e
    output="$(
        cd "$fixture" && bash "$pr_runner" "$@" 2>&1
    )"
    status=$?
    set -e
    RUNNER_STATUS="$status"
    RUNNER_OUTPUT="$output"
}

assert_no_commit_or_pr() {
    local pkg="$1"
    local extra_branches
    git -C "$fixture" diff --quiet -- dev.Dockerfile \
        || die "${pkg}: fixture dev.Dockerfile changed"
    if [[ -s "$gh_log" ]]; then
        die "${pkg}: gh was invoked: $(cat "$gh_log")"
    fi
    extra_branches="$(git -C "$origin" for-each-ref --format='%(refname:short)' refs/heads | grep -v '^main$' || true)"
    [[ -z "$extra_branches" ]] || die "${pkg}: origin grew extra branches: ${extra_branches}"
}

original_dockerfile="$(git -C "$fixture" hash-object dev.Dockerfile)"
printf '\n# local edit\n' >> "${fixture}/dev.Dockerfile"
printf 'staged\n' > "${fixture}/staged.txt"
git -C "$fixture" add -- staged.txt
printf 'dirty\n' > "${fixture}/dirty.txt"
mkdir -p "${fixture}/untracked-dir"
printf 'nested\n' > "${fixture}/untracked-dir/file.txt"
: > "$invocation_log"
rm -f "$gh_log"
run_runner grok
[[ "$RUNNER_STATUS" -eq 0 ]] || die "dirty worktree exited ${RUNNER_STATUS}: ${RUNNER_OUTPUT}"
printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'discarded outstanding changes:' \
    || die "dirty worktree output missing discard notice: ${RUNNER_OUTPUT}"
printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'staged.txt' \
    || die "discard notice did not list staged.txt: ${RUNNER_OUTPUT}"
printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'dirty.txt' \
    || die "discard notice did not list dirty.txt: ${RUNNER_OUTPUT}"
[[ "$(git -C "$fixture" hash-object dev.Dockerfile)" == "$original_dockerfile" ]] \
    || die "dirty worktree left dev.Dockerfile modified"
[[ ! -e "${fixture}/staged.txt" ]] || die "dirty worktree left staged.txt"
[[ ! -e "${fixture}/dirty.txt" ]] || die "dirty worktree left dirty.txt"
[[ ! -e "${fixture}/untracked-dir" ]] || die "dirty worktree left untracked-dir"
[[ -z "$(git -C "$fixture" status --porcelain=v1 --untracked-files=normal)" ]] \
    || die "worktree still dirty after discard: $(git -C "$fixture" status --porcelain=v1 --untracked-files=normal)"
[[ "$(cat "$invocation_log")" == "update-grok.sh" ]] \
    || die "dirty worktree did not run updater: $(cat "$invocation_log")"
assert_no_commit_or_pr "dirty discard"
printf 'ok: dirty worktree is discarded and the update continues\n'

for pkg in "${packages[@]}"; do
    : > "$invocation_log"
    rm -f "$gh_log"

    run_runner "$pkg"
    [[ "$RUNNER_STATUS" -eq 0 ]] || die "${pkg}: clean no-update exited ${RUNNER_STATUS}: ${RUNNER_OUTPUT}"
    printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'no update detected: dev.Dockerfile is unchanged' \
        || die "${pkg}: missing no-update message: ${RUNNER_OUTPUT}"
    [[ "$(cat "$invocation_log")" == "update-${pkg}.sh" ]] \
        || die "${pkg}: expected updater update-${pkg}.sh, got: $(cat "$invocation_log")"
    assert_no_commit_or_pr "$pkg"
    printf 'ok: %s dispatched matching updater and skipped commit/PR\n' "$pkg"
    printf 'invocation: %s\n' "$(cat "$invocation_log")"
    printf '%s\n' "$RUNNER_OUTPUT" | grep -F 'no update detected: dev.Dockerfile is unchanged'
    printf 'no commit or PR created\n'
done

: > "$invocation_log"
rm -f "$gh_log"
run_runner "not-a-package"
[[ "$RUNNER_STATUS" -ne 0 ]] || die "unknown package exited 0: ${RUNNER_OUTPUT}"
printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'unknown package' \
    || die "unknown package output missing unknown-package error: ${RUNNER_OUTPUT}"
printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'claude' \
    || die "unknown package error does not name claude: ${RUNNER_OUTPUT}"
[[ ! -s "$invocation_log" ]] || die "unknown package invoked an updater: $(cat "$invocation_log")"
assert_no_commit_or_pr "unknown package"
printf 'ok: unknown package exits non-zero (%s)\n' "$(printf '%s\n' "$RUNNER_OUTPUT" | grep -F 'unknown package' | head -n 1)"

: > "$invocation_log"
rm -f "$gh_log"
run_runner grok codex
[[ "$RUNNER_STATUS" -eq 0 ]] || die "batch no-update exited ${RUNNER_STATUS}: ${RUNNER_OUTPUT}"
printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'no update detected: dev.Dockerfile is unchanged' \
    || die "batch no-update missing unchanged message: ${RUNNER_OUTPUT}"
[[ "$(cat "$invocation_log")" == $'update-grok.sh\nupdate-codex.sh' ]] \
    || die "batch no-update invocations: $(cat "$invocation_log")"
assert_no_commit_or_pr "batch no-update"
printf 'ok: batch with no pin changes opens no PR\n'

: > "$invocation_log"
rm -f "$gh_log"
run_runner grok 9.9.9
[[ "$RUNNER_STATUS" -eq 0 ]] || die "legacy version arg exited ${RUNNER_STATUS}: ${RUNNER_OUTPUT}"
[[ "$(cat "$invocation_log")" == $'update-grok.sh\nargs:9.9.9' ]] \
    || die "legacy version arg invocations: $(cat "$invocation_log")"
assert_no_commit_or_pr "legacy version arg"
printf 'ok: PACKAGE VERSION passes the release to one updater\n'

: > "$invocation_log"
rm -f "$gh_log"
run_runner grok@9.9.9 codex@rust-v0.1.0
[[ "$RUNNER_STATUS" -eq 0 ]] || die "package@version exited ${RUNNER_STATUS}: ${RUNNER_OUTPUT}"
[[ "$(cat "$invocation_log")" == $'update-grok.sh\nargs:9.9.9\nupdate-codex.sh\nargs:rust-v0.1.0' ]] \
    || die "package@version invocations: $(cat "$invocation_log")"
assert_no_commit_or_pr "package@version"
printf 'ok: PACKAGE@VERSION passes each release in one invocation\n'

: > "$invocation_log"
rm -f "$gh_log"
run_runner grok grok
[[ "$RUNNER_STATUS" -ne 0 ]] || die "duplicate package exited 0: ${RUNNER_OUTPUT}"
printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'duplicate package: grok' \
    || die "duplicate package output: ${RUNNER_OUTPUT}"
[[ ! -s "$invocation_log" ]] || die "duplicate package invoked an updater: $(cat "$invocation_log")"
assert_no_commit_or_pr "duplicate package"
printf 'ok: duplicate package exits non-zero\n'

: > "$invocation_log"
rm -f "$gh_log"
export UPDATE_SOFTWARE_MUTATE=grok,codex
export GH_ALLOW_PR_CREATE=1
run_runner grok codex stripe
unset UPDATE_SOFTWARE_MUTATE GH_ALLOW_PR_CREATE
[[ "$RUNNER_STATUS" -eq 0 ]] || die "batch update exited ${RUNNER_STATUS}: ${RUNNER_OUTPUT}"
printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'no update detected: stripe' \
    || die "batch update did not report unchanged stripe: ${RUNNER_OUTPUT}"
[[ "$(printf '%s\n' "$RUNNER_OUTPUT" | grep -c '^branch: ')" -eq 1 ]] \
    || die "batch update branch lines: ${RUNNER_OUTPUT}"
[[ "$(printf '%s\n' "$RUNNER_OUTPUT" | grep -c '^commit: ')" -eq 1 ]] \
    || die "batch update commit lines: ${RUNNER_OUTPUT}"
[[ "$(printf '%s\n' "$RUNNER_OUTPUT" | grep -c '^pr: ')" -eq 1 ]] \
    || die "batch update pr lines: ${RUNNER_OUTPUT}"
printf '%s\n' "$RUNNER_OUTPUT" | grep -Fq 'pr: https://example.test/pull/1' \
    || die "batch update pr url: ${RUNNER_OUTPUT}"
[[ "$(grep -c 'pr create' "$gh_log")" -eq 1 ]] \
    || die "batch update invoked gh more than once: $(cat "$gh_log")"
batch_branch="$(printf '%s\n' "$RUNNER_OUTPUT" | sed -n 's/^branch: //p')"
[[ "$batch_branch" == update-software ]] || die "batch branch: ${batch_branch}"
[[ "$(git -C "$origin" rev-list --count "main..${batch_branch}")" -eq 1 ]] \
    || die "batch branch does not have one commit"
[[ "$(git -C "$origin" log -1 --format=%s "$batch_branch")" == "Update dev image software pins" ]] \
    || die "batch commit subject: $(git -C "$origin" log -1 --format=%s "$batch_branch")"
batch_df="$(git -C "$origin" show "${batch_branch}:dev.Dockerfile")"
printf '%s\n' "$batch_df" | grep -Fq 'ARG GROK_CLI_VERSION=9.9.9' \
    || die "batch commit missing grok pin"
printf '%s\n' "$batch_df" | grep -Fq 'ARG CODEX_VERSION=9.9.9' \
    || die "batch commit missing codex pin"
printf '%s\n' "$batch_df" | grep -Fq 'ARG STRIPE_CLI_VERSION=0.0.0' \
    || die "batch commit changed unchanged stripe pin"
printf 'ok: several package updates open one PR\n'

printf 'ALL CHECKS PASSED\n'
