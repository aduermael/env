#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
dockerfile="${DOCKERFILE:-${repo_root}/dev.Dockerfile}"
stripe_cli_release_base_url="${STRIPE_CLI_RELEASE_BASE_URL:-https://github.com/stripe/stripe-cli/releases/download}"
stripe_cli_latest_url="${STRIPE_CLI_LATEST_URL:-https://github.com/stripe/stripe-cli/releases/latest}"
requested_version="${1:-latest}"
cleanup_tmpdir=""

usage() {
    cat <<'EOF'
Usage: scripts/update-stripe.sh [latest|VERSION]

Updates the Stripe CLI pin in dev.Dockerfile.
Without a version, tracks the newest stable release.

Examples:
  scripts/update-stripe.sh
  scripts/update-stripe.sh 1.55.20
  scripts/update-stripe.sh v1.55.20

Environment:
  DOCKERFILE                    Path to the Dockerfile to update. Defaults to dev.Dockerfile.
  STRIPE_CLI_RELEASE_BASE_URL   Base URL for versioned Stripe CLI release assets.
                                Defaults to https://github.com/stripe/stripe-cli/releases/download.
  STRIPE_CLI_LATEST_URL         URL whose final redirect names the newest stable release.
                                Defaults to https://github.com/stripe/stripe-cli/releases/latest.
EOF
}

die() {
    printf 'error: %s\n' "$*" >&2
    exit 1
}

require_command() {
    command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

sha256_file() {
    local path="$1"
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$path" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$path" | awk '{print $1}'
    else
        die "required command not found: sha256sum or shasum"
    fi
}

validate_version() {
    local version="$1"
    [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "unexpected Stripe CLI version: $version"
}

latest_release_version() {
    local url tag version

    url="$(curl -fsSL --retry 3 --retry-delay 2 -o /dev/null -w '%{url_effective}' "$stripe_cli_latest_url")"
    tag="${url##*/}"
    tag="${tag%%\?*}"
    [[ "$tag" == v* ]] || die "could not resolve latest Stripe CLI release from ${url}"
    version="${tag#v}"
    validate_version "$version"
    printf '%s\n' "$version"
}

normalize_release_version() {
    local input="$1"
    local stripped
    case "$input" in
        latest|"")
            latest_release_version
            ;;
        v*)
            stripped="${input#v}"
            validate_version "$stripped"
            printf '%s\n' "$stripped"
            ;;
        *)
            validate_version "$input"
            printf '%s\n' "$input"
            ;;
    esac
}

asset_name() {
    local version="$1"
    local arch="$2"
    printf 'stripe_%s_linux_%s.tar.gz\n' "$version" "$arch"
}

official_checksum() {
    local checksums_file="$1"
    local asset="$2"
    local expected

    expected="$(awk -v asset="$asset" '$2 == asset { print $1; found = 1 } END { exit !found }' "$checksums_file")" ||
        die "checksums file does not list ${asset}"
    [[ "$expected" =~ ^[0-9a-f]{64}$ ]] || die "unexpected official checksum for ${asset}: ${expected}"
    printf '%s\n' "$expected"
}

download_asset() {
    local version="$1"
    local arch="$2"
    local output="$3"
    local checksums_file="$4"
    local asset url expected actual

    asset="$(asset_name "$version" "$arch")"
    url="${stripe_cli_release_base_url%/}/v${version}/${asset}"

    printf 'download: %s\n' "$asset"
    curl -fsSL --retry 3 --retry-delay 2 -o "$output" "$url"
    [[ -s "$output" ]] || die "downloaded asset is empty: ${asset}"
    tar -tzf "$output" | grep -Eq '^stripe$' ||
        die "asset ${asset} does not contain stripe"

    expected="$(official_checksum "$checksums_file" "$asset")"
    actual="$(sha256_file "$output")"
    [[ "$actual" == "$expected" ]] ||
        die "${asset} digest mismatch (official ${expected}, got ${actual})"
}

update_dockerfile() {
    local version="$1"
    local sha_amd64="$2"
    local sha_arm64="$3"
    local tmp

    [[ -f "$dockerfile" ]] || die "Dockerfile not found: $dockerfile"
    tmp="$(mktemp "${TMPDIR:-/tmp}/update-stripe-dockerfile.XXXXXX")"

    awk \
        -v version="$version" \
        -v sha_amd64="$sha_amd64" \
        -v sha_arm64="$sha_arm64" \
        '
        /^ARG STRIPE_CLI_VERSION=/ {
            print "ARG STRIPE_CLI_VERSION=" version
            saw_version = 1
            next
        }
        /^ARG STRIPE_CLI_SHA256_AMD64=/ {
            print "ARG STRIPE_CLI_SHA256_AMD64=" sha_amd64
            saw_amd64 = 1
            next
        }
        /^ARG STRIPE_CLI_SHA256_ARM64=/ {
            print "ARG STRIPE_CLI_SHA256_ARM64=" sha_arm64
            saw_arm64 = 1
            next
        }
        { print }
        END {
            if (!saw_version || !saw_amd64 || !saw_arm64) {
                exit 1
            }
        }
        ' "$dockerfile" > "$tmp" || {
            rm -f "$tmp"
            die "could not update Stripe CLI ARGs in $dockerfile"
        }

    cp "$tmp" "$dockerfile"
    rm -f "$tmp"
}

smoke_check_host_binary() {
    local version="$1"
    local tmpdir="$2"
    local amd64_tar="$3"
    local arm64_tar="$4"
    local kernel arch target tarball smoke_dir out

    kernel="$(uname -s)"
    arch="$(uname -m)"

    case "${kernel}/${arch}" in
        Linux/x86_64|Linux/amd64)
            target="x86_64"
            tarball="$amd64_tar"
            ;;
        Linux/aarch64|Linux/arm64)
            target="arm64"
            tarball="$arm64_tar"
            ;;
        *)
            printf 'skip: host binary smoke check is only run on Linux amd64/arm64\n'
            return 0
            ;;
    esac

    smoke_dir="${tmpdir}/smoke"
    mkdir -p "$smoke_dir"
    tar --no-same-owner -xzf "$tarball" -C "$smoke_dir"
    chmod +x "${smoke_dir}/stripe"
    out="$(HOME="${smoke_dir}/home" STRIPE_NO_UPDATE_CHECK=1 "${smoke_dir}/stripe" version 2>&1)"
    printf '%s\n' "$out" | grep -Fx "stripe version ${version}" ||
        die "unexpected Stripe CLI version output: ${out}"
    printf 'ok: stripe-%s version -> %s\n' "$target" "$(printf '%s\n' "$out" | head -n 1)"
}

main() {
    if [[ "$#" -gt 1 ]]; then
        usage
        die "expected at most one argument"
    fi

    if [[ "${requested_version}" == "-h" || "${requested_version}" == "--help" ]]; then
        usage
        exit 0
    fi

    require_command awk
    require_command curl
    require_command grep
    require_command mktemp
    require_command tar

    local version tmpdir checksums_file amd64_tar arm64_tar sha_amd64 sha_arm64
    version="$(normalize_release_version "$requested_version")"

    tmpdir="$(mktemp -d "${TMPDIR:-/tmp}/update-stripe.XXXXXX")"
    cleanup_tmpdir="$tmpdir"
    trap 'rm -rf "$cleanup_tmpdir"' EXIT

    printf 'release: %s\n' "$version"
    checksums_file="${tmpdir}/stripe-linux-checksums.txt"
    curl -fsSL --retry 3 --retry-delay 2 -o "$checksums_file" \
        "${stripe_cli_release_base_url%/}/v${version}/stripe-linux-checksums.txt"
    [[ -s "$checksums_file" ]] || die "downloaded checksums file is empty for Stripe CLI ${version}"

    amd64_tar="${tmpdir}/stripe-linux-x86_64.tar.gz"
    arm64_tar="${tmpdir}/stripe-linux-arm64.tar.gz"

    download_asset "$version" "x86_64" "$amd64_tar" "$checksums_file"
    download_asset "$version" "arm64" "$arm64_tar" "$checksums_file"

    sha_amd64="$(sha256_file "$amd64_tar")"
    sha_arm64="$(sha256_file "$arm64_tar")"

    update_dockerfile "$version" "$sha_amd64" "$sha_arm64"
    smoke_check_host_binary "$version" "$tmpdir" "$amd64_tar" "$arm64_tar"

    printf 'updated: %s\n' "$dockerfile"
    printf 'STRIPE_CLI_VERSION=%s\n' "$version"
    printf 'STRIPE_CLI_SHA256_AMD64=%s\n' "$sha_amd64"
    printf 'STRIPE_CLI_SHA256_ARM64=%s\n' "$sha_arm64"
}

main "$@"
