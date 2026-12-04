#!/usr/bin/env bash
set -euo pipefail

repo_root=""
tmpdir=""
worktree=""
package=""
updater_rel=""
version_arg=""
display_name=""
checksum_blurb=""

die() {
    printf 'error: %s\n' "$*" >&2
    exit 1
}

require_command() {
    command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

usage() {
    cat <<'EOF'
Usage: update-software-pr.sh PACKAGE[@VERSION]...
       update-software-pr.sh PACKAGE [latest|VERSION|TAG]

PACKAGE is one of: grok, codex, cursor, gcloud-cli, kubectl, dagger, claude, terraform, playwright, gh, herdr, herdr-core, stripe

Runs each package's ./scripts/update-*.sh in one fresh origin/main worktree.
If dev.Dockerfile changes, creates one branch, pushes it, and opens one PR.
EOF
}

known_package() {
    case "$1" in
        grok|codex|cursor|gcloud-cli|kubectl|dagger|claude|terraform|playwright|gh|herdr|herdr-core|stripe)
            return 0
            ;;
        *)
            return 1
            ;;
    esac
}

configure_package() {
    known_package "$1" || {
        usage >&2
        die "unknown package: $1 (expected grok, codex, cursor, gcloud-cli, kubectl, dagger, claude, terraform, playwright, gh, herdr, herdr-core, or stripe)"
    }
    case "$1" in
        grok)
            updater_rel="scripts/update-grok.sh"
            version_arg="GROK_CLI_VERSION"
            display_name="Grok Build"
            checksum_blurb="update amd64 and arm64 checksums for the new release"
            ;;
        codex)
            updater_rel="scripts/update-codex.sh"
            version_arg="CODEX_VERSION"
            display_name="Codex"
            checksum_blurb="update amd64 and arm64 checksums for the new release"
            ;;
        cursor)
            updater_rel="scripts/update-cursor.sh"
            version_arg="CURSOR_CLI_VERSION"
            display_name="Cursor CLI"
            checksum_blurb="update amd64 and arm64 checksums for the new release"
            ;;
        gcloud-cli)
            updater_rel="scripts/update-gcloud-cli.sh"
            version_arg="GCLOUD_CLI_VERSION"
            display_name="gcloud CLI"
            checksum_blurb="update amd64 and arm64 checksums for the new rapid-channel SDK archive"
            ;;
        kubectl)
            updater_rel="scripts/update-kubectl.sh"
            version_arg="KUBECTL_VERSION"
            display_name="kubectl"
            checksum_blurb="update amd64 and arm64 checksums for the new Kubernetes release"
            ;;
        dagger)
            updater_rel="scripts/update-dagger.sh"
            version_arg="DAGGER_CLI_VERSION"
            display_name="Dagger CLI"
            checksum_blurb="update amd64 and arm64 checksums for the new Dagger CLI release"
            ;;
        terraform)
            updater_rel="scripts/update-terraform.sh"
            version_arg="TERRAFORM_VERSION"
            display_name="Terraform"
            checksum_blurb="update amd64 and arm64 checksums for the new Terraform release"
            ;;
        claude)
            updater_rel="scripts/update-claude.sh"
            version_arg="CLAUDE_CODE_VERSION"
            display_name="Claude Code CLI"
            checksum_blurb="update the Claude Code CLI version pin"
            ;;
        playwright)
            updater_rel="scripts/update-playwright.sh"
            version_arg="PLAYWRIGHT_VERSION"
            display_name="Playwright browser dependencies"
            checksum_blurb="install the Chromium and WebKit system libraries this Playwright release lists"
            ;;
        gh)
            updater_rel="scripts/update-gh.sh"
            version_arg="GITHUB_CLI_VERSION"
            display_name="GitHub CLI"
            checksum_blurb="update amd64 and arm64 checksums for the new GitHub CLI release"
            ;;
        herdr)
            updater_rel="scripts/update-herdr.sh"
            version_arg="HERDR_VERSION"
            display_name="herdr"
            checksum_blurb="update amd64 and arm64 checksums for the new herdr release"
            ;;
        herdr-core)
            updater_rel="scripts/update-herdr-core.sh"
            version_arg="HERDR_CORE_VERSION"
            display_name="herdr-core"
            checksum_blurb="update amd64 and arm64 checksums for the new herdr-core release"
            ;;
        stripe)
            updater_rel="scripts/update-stripe.sh"
            version_arg="STRIPE_CLI_VERSION"
            display_name="Stripe CLI"
            checksum_blurb="update amd64 and arm64 checksums for the new Stripe CLI release"
            ;;
    esac
    package="$1"
}

dirty_status() {
    git -C "$1" status --porcelain=v1 --untracked-files=normal
}

single_dockerfile_change_only() {
    local line path status
    status="$(git status --porcelain=v1 --untracked-files=normal)"
    [[ -n "$status" ]] || return 1

    while IFS= read -r line; do
        [[ -n "$line" ]] || continue
        path="${line:3}"
        [[ "$path" == "dev.Dockerfile" ]] || return 1
    done <<< "$status"
}

branch_exists() {
    local branch="$1"
    git show-ref --verify --quiet "refs/heads/${branch}" && return 0
    git ls-remote --exit-code --heads origin "$branch" >/dev/null 2>&1
}

sanitize_branch_component() {
    printf '%s' "$1" | tr -c 'A-Za-z0-9._-' '-'
}

ensure_only_dockerfile() {
    local status
    status="$(git -C "$worktree" status --porcelain=v1 --untracked-files=normal)"
    [[ -n "$status" ]] || return 0
    (cd "$worktree" && single_dockerfile_change_only) || {
        git -C "$worktree" status --short >&2
        die "updater for ${1} changed files other than dev.Dockerfile"
    }
}

main() {
    if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
        usage
        exit 0
    fi

    [[ "$#" -ge 1 ]] || {
        usage >&2
        die "expected at least one PACKAGE"
    }

    local -a pkg_names=()
    local -a pkg_releases=()
    local arg name release seen=" "

    if [[ "$#" -eq 2 && "$2" != *@* ]] && ! known_package "$2"; then
        pkg_names=("$1")
        pkg_releases=("$2")
    else
        for arg in "$@"; do
            if [[ "$arg" == *@* ]]; then
                name="${arg%%@*}"
                release="${arg#*@}"
                [[ -n "$name" && -n "$release" ]] || die "expected PACKAGE@VERSION, got: ${arg}"
            else
                name="$arg"
                release=""
            fi
            known_package "$name" || {
                usage >&2
                die "unknown package: ${name} (expected grok, codex, cursor, gcloud-cli, kubectl, dagger, claude, terraform, playwright, gh, herdr, herdr-core, or stripe)"
            }
            [[ "$seen" != *" ${name} "* ]] || die "duplicate package: ${name}"
            seen+="${name} "
            pkg_names+=("$name")
            pkg_releases+=("$release")
        done
    fi

    require_command git
    require_command gh

    local dirty version branch base_branch body_file commit_file commit_sha pr_url
    local i release_arg before after count
    repo_root="$(git rev-parse --show-toplevel 2>/dev/null)" || die "not inside a Git repository"
    [[ -f "${repo_root}/dev.Dockerfile" ]] || die "missing dev.Dockerfile"

    for name in "${pkg_names[@]}"; do
        configure_package "$name"
        [[ -x "${repo_root}/${updater_rel}" ]] || die "missing executable: ./${updater_rel}"
    done

    dirty="$(dirty_status "$repo_root")"
    if [[ -n "$dirty" ]]; then
        printf '%s\n' "$dirty" >&2
        die "working tree is dirty; commit, stash, or remove changes before running this skill"
    fi

    git -C "$repo_root" fetch origin main

    tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/update-software-pr.XXXXXX")"
    worktree="${tmpdir}/worktree"
    body_file="${tmpdir}/pr-body.md"
    commit_file="${tmpdir}/commit-msg.txt"

    cleanup() {
        if [[ -n "${repo_root:-}" && -n "${worktree:-}" ]]; then
            git -C "$repo_root" worktree remove --force "$worktree" >/dev/null 2>&1 || true
        fi
        if [[ -n "${tmpdir:-}" ]]; then
            rm -rf "$tmpdir"
        fi
    }
    trap cleanup EXIT

    git -C "$repo_root" worktree add --detach "$worktree" origin/main

    local -a updated_packages=()
    local -a updated_releases=()
    local -a updated_versions=()
    local -a updated_displays=()
    local -a updated_blurbs=()
    local -a updated_updaters=()

    for i in "${!pkg_names[@]}"; do
        configure_package "${pkg_names[$i]}"
        release_arg="${pkg_releases[$i]}"
        before="$(git -C "$worktree" hash-object dev.Dockerfile)"
        if [[ -n "$release_arg" ]]; then
            (cd "$worktree" && "./${updater_rel}" "$release_arg")
        else
            (cd "$worktree" && "./${updater_rel}")
        fi
        ensure_only_dockerfile "$package"
        after="$(git -C "$worktree" hash-object dev.Dockerfile)"
        if [[ "$before" == "$after" ]]; then
            if [[ "${#pkg_names[@]}" -gt 1 ]]; then
                printf 'no update detected: %s\n' "$package"
            fi
            continue
        fi
        version="$(sed -n "s/^ARG ${version_arg}=//p" "${worktree}/dev.Dockerfile" | head -n 1)"
        [[ -n "$version" ]] || die "could not read ${version_arg} from dev.Dockerfile"
        updated_packages+=("$package")
        updated_releases+=("$release_arg")
        updated_versions+=("$version")
        updated_displays+=("$display_name")
        updated_blurbs+=("$checksum_blurb")
        updated_updaters+=("$updater_rel")
    done

    if [[ "${#updated_packages[@]}" -eq 0 ]]; then
        printf 'no update detected: dev.Dockerfile is unchanged\n'
        exit 0
    fi

    count="${#updated_packages[@]}"
    if [[ "$count" -eq 1 ]]; then
        base_branch="update-${updated_packages[0]}-$(sanitize_branch_component "${updated_versions[0]}")"
    else
        base_branch="update-software"
    fi
    branch="$base_branch"
    if (cd "$worktree" && branch_exists "$branch"); then
        branch="${base_branch}-$(date -u +%Y%m%d%H%M%S)"
    fi

    if [[ "$count" -eq 1 ]]; then
        printf 'Update %s to %s\n' "${updated_displays[0]}" "${updated_versions[0]}" > "$commit_file"
    else
        printf 'Update dev image software pins\n\n' > "$commit_file"
        for i in "${!updated_packages[@]}"; do
            printf -- '- %s %s\n' "${updated_displays[$i]}" "${updated_versions[$i]}" >> "$commit_file"
        done
    fi

    {
        printf '## Summary\n'
        for i in "${!updated_packages[@]}"; do
            printf -- '- update %s to %s in the dev image\n' "${updated_displays[$i]}" "${updated_versions[$i]}"
            printf -- '- %s\n' "${updated_blurbs[$i]}"
        done
        printf '\n## Tests\n'
        for i in "${!updated_packages[@]}"; do
            if [[ -n "${updated_releases[$i]}" ]]; then
                printf -- '- ./%s %s\n' "${updated_updaters[$i]}" "${updated_releases[$i]}"
            else
                printf -- '- ./%s\n' "${updated_updaters[$i]}"
            fi
        done
    } > "$body_file"

    git -C "$worktree" switch -c "$branch"
    git -C "$worktree" add dev.Dockerfile
    git -C "$worktree" commit -F "$commit_file"
    git -C "$worktree" push -u origin "$branch"

    if [[ "$count" -eq 1 ]]; then
        pr_url="$(cd "$worktree" && gh pr create --base main --head "$branch" --title "Update ${updated_displays[0]} to ${updated_versions[0]}" --body-file "$body_file")"
    else
        pr_url="$(cd "$worktree" && gh pr create --base main --head "$branch" --title "Update dev image software pins" --body-file "$body_file")"
    fi
    commit_sha="$(git -C "$worktree" rev-parse --short HEAD)"

    printf 'branch: %s\n' "$branch"
    printf 'commit: %s\n' "$commit_sha"
    printf 'pr: %s\n' "$pr_url"
}

main "$@"
