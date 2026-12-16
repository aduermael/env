#!/usr/bin/env bash
# Structural + network smoke test for scripts/update-dagger.sh.
# Drives the shipped updater against a fixture copy of dev.Dockerfile:
# corrupt the Dagger CLI SHA ARGs, pin the currently shipped DAGGER_CLI_VERSION,
# and assert the version is unchanged while both SHA ARGs are restored to the
# live Dagger release digests.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
dockerfile="${DOCKERFILE:-${repo_root}/dev.Dockerfile}"
update_script="${repo_root}/scripts/update-dagger.sh"
pr_runner="${repo_root}/.codex/skills/update-software/scripts/update-software-pr.sh"
tmpdir=""

die() {
    printf 'FAIL: %s\n' "$*" >&2
    exit 1
}

cleanup() {
    if [[ -n "${tmpdir}" && -d "${tmpdir}" ]]; then
        rm -rf "${tmpdir}"
    fi
}
trap cleanup EXIT

require_command() {
    command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

arg_value() {
    local name="$1"
    local file="${2:-$dockerfile}"
    local line
    line="$(grep -E "^ARG ${name}=" "$file" || true)"
    [[ -n "$line" ]] || die "missing ARG ${name}= in ${file}"
    printf '%s\n' "${line#ARG ${name}=}"
}

require_command grep
require_command awk
require_command mktemp
require_command bash
require_command sed
require_command git
require_command sort
require_command tail
require_command uniq

[[ -f "$dockerfile" ]] || die "Dockerfile not found: $dockerfile"
[[ -f "$update_script" ]] || die "update script not found: $update_script"
[[ -f "$pr_runner" ]] || die "PR runner not found: $pr_runner"

bash -n "$update_script" || die "bash -n failed for update-dagger.sh"
bash -n "$pr_runner" || die "bash -n failed for update-software-pr.sh"

version="$(arg_value DAGGER_CLI_VERSION)"
sha_amd64="$(arg_value DAGGER_CLI_SHA256_AMD64)"
sha_arm64="$(arg_value DAGGER_CLI_SHA256_ARM64)"

[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-beta\.[0-9]+)?$ ]] || die "DAGGER_CLI_VERSION must be vX.Y.Z or v1.0.0-beta.N, got: $version"
[[ "$sha_amd64" =~ ^[0-9a-f]{64}$ ]] || die "amd64 SHA must be lowercase hex"
[[ "$sha_arm64" =~ ^[0-9a-f]{64}$ ]] || die "arm64 SHA must be lowercase hex"

# Expected digests come from the shipped Dockerfile pin, not a hardcoded
# constant. The updater re-downloads the live Dagger archives for this
# version and must restore those same checksums.
tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/test-update-dagger.XXXXXX")"
fixture_df="${tmpdir}/dev.Dockerfile"
cp "$dockerfile" "$fixture_df"

# Corrupt Dagger CLI SHAs so a successful rewrite is observable
sed -i \
    -e 's/^ARG DAGGER_CLI_SHA256_AMD64=.*/ARG DAGGER_CLI_SHA256_AMD64=0000000000000000000000000000000000000000000000000000000000000000/' \
    -e 's/^ARG DAGGER_CLI_SHA256_ARM64=.*/ARG DAGGER_CLI_SHA256_ARM64=1111111111111111111111111111111111111111111111111111111111111111/' \
    "$fixture_df"

[[ "$(arg_value DAGGER_CLI_SHA256_AMD64 "$fixture_df")" == "0000000000000000000000000000000000000000000000000000000000000000" ]] \
    || die "failed to corrupt fixture amd64 SHA"
[[ "$(arg_value DAGGER_CLI_SHA256_ARM64 "$fixture_df")" == "1111111111111111111111111111111111111111111111111111111111111111" ]] \
    || die "failed to corrupt fixture arm64 SHA"

DOCKERFILE="$fixture_df" bash "$update_script" "$version"

rewritten_version="$(arg_value DAGGER_CLI_VERSION "$fixture_df")"
rewritten_amd64="$(arg_value DAGGER_CLI_SHA256_AMD64 "$fixture_df")"
rewritten_arm64="$(arg_value DAGGER_CLI_SHA256_ARM64 "$fixture_df")"

[[ "$rewritten_version" == "$version" ]] || die "update-dagger.sh did not keep DAGGER_CLI_VERSION=${version} (got ${rewritten_version})"
[[ "$rewritten_amd64" == "$sha_amd64" ]] || die "update-dagger.sh did not restore amd64 SHA to live digest (got ${rewritten_amd64})"
[[ "$rewritten_arm64" == "$sha_arm64" ]] || die "update-dagger.sh did not restore arm64 SHA to live digest (got ${rewritten_arm64})"

grep -Fq 'dagger_file="dagger_${DAGGER_CLI_VERSION}_linux_${dagger_arch}.tar.gz"' "$fixture_df" \
    || die "update-dagger.sh rewrite dropped Dagger archive filename line"
grep -Fq 'https://dl.dagger.io/dagger/releases/${dagger_version}/${dagger_file}' "$fixture_df" \
    || die "update-dagger.sh rewrite dropped Dagger download URL"
grep -Fq 'install -D -m 0755 /tmp/dagger-cli/dagger /usr/local/libexec/dagger' "$fixture_df" \
    || die "update-dagger.sh rewrite dropped dagger install line"

# The shared engine is pinned through this label, so it follows the ARG.
grep -Fxq 'LABEL com.aduermael.env.devenv.dagger="${DAGGER_CLI_VERSION}"' "$fixture_df" \
    || die "update-dagger.sh rewrite dropped the shared engine release label"

printf 'ok: update-dagger.sh restored Dagger CLI SHA ARGs for %s\n' "$version"

# No version argument stays on v1.0.0-beta.28 while Dagger has no stable v1 tag.
# When a stable v1 tag appears, this check fails so the hold is updated on purpose.
stable_v1="$(
    git ls-remote --tags https://github.com/dagger/dagger.git 'v1.*' |
        awk '
            {
                tag = $2
                sub(/^refs\/tags\//, "", tag)
                sub(/\^\{\}$/, "", tag)
                if (tag ~ /^v1\.[0-9]+\.[0-9]+$/) print tag
            }
        ' |
        sort -V |
        uniq |
        tail -n 1
)"
[[ -z "$stable_v1" ]] || die "Dagger published stable ${stable_v1}; update the v1.0.0-beta.28 hold in update-dagger.sh and this test"

hold_df="${tmpdir}/hold.Dockerfile"
cp "$dockerfile" "$hold_df"
DOCKERFILE="$hold_df" bash "$update_script"
hold_version="$(arg_value DAGGER_CLI_VERSION "$hold_df")"
hold_amd64="$(arg_value DAGGER_CLI_SHA256_AMD64 "$hold_df")"
hold_arm64="$(arg_value DAGGER_CLI_SHA256_ARM64 "$hold_df")"
[[ "$hold_version" == "v1.0.0-beta.28" ]] || die "update-dagger.sh without a version moved off v1.0.0-beta.28 (got ${hold_version})"
[[ "$hold_amd64" == "$sha_amd64" ]] || die "update-dagger.sh without a version changed the amd64 SHA (got ${hold_amd64})"
[[ "$hold_arm64" == "$sha_arm64" ]] || die "update-dagger.sh without a version changed the arm64 SHA (got ${hold_arm64})"
printf 'ok: update-dagger.sh without a version stayed on %s\n' "$hold_version"

printf 'ALL CHECKS PASSED\n'
