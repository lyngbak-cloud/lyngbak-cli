#!/bin/sh
# Copyright (c) 2026 Lyngbak
# SPDX-License-Identifier: MIT
# Author: Chris Taraszka <chris@lyngbak.com>

# Installs the lyngbak CLI from GitHub Releases.
#
#   curl -fsSL https://raw.githubusercontent.com/lyngbak-cloud/lyngbak-cli/main/install.sh | sh
#
# LYNGBAK_VERSION=v0.3.0      install that tag instead of the latest release
# LYNGBAK_INSTALL_DIR=<dir>   install there instead of /usr/local/bin
# LYNGBAK_GITHUB_TOKEN=<tok>  optional GitHub token for the API request
#                           (GITHUB_TOKEN, GH_TOKEN or `gh auth token` are used when unset)
set -eu

LYNGBAK_VERSION="${LYNGBAK_VERSION:-}"
LYNGBAK_INSTALL_DIR="${LYNGBAK_INSTALL_DIR:-}"
LYNGBAK_GITHUB_TOKEN="${LYNGBAK_GITHUB_TOKEN:-}"
LYNGBAK_RELEASES_URL="${LYNGBAK_RELEASES_URL:-}"
LYNGBAK_GITHUB_API="${LYNGBAK_GITHUB_API:-}"

repo="lyngbak-cloud/lyngbak-cli"
releases_url="${LYNGBAK_RELEASES_URL:-https://github.com/$repo/releases}"
api_base="${LYNGBAK_GITHUB_API:-https://api.github.com}"
api_url="$api_base/repos/$repo/releases"

fail() {
	echo "lyngbak install: $*" >&2
	exit 1
}

auth_headers=""

fetch() {
	if [ -n "$auth_headers" ]; then
		curl -fsSL -H "@$auth_headers" -H "Accept: ${3:-application/vnd.github+json}" -o "$2" "$1"
	elif command -v curl >/dev/null 2>&1; then
		curl -fsSL -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1"
	else
		fail "curl or wget is required"
	fi
}

github_token() {
	for value in "${LYNGBAK_GITHUB_TOKEN:-}" "${GITHUB_TOKEN:-}" "${GH_TOKEN:-}"; do
		if [ -n "$value" ]; then
			printf '%s' "$value"
			return
		fi
	done
	if command -v gh >/dev/null 2>&1; then
		gh auth token 2>/dev/null || true
	fi
}

setup_auth() {
	token=$(github_token)
	[ -n "$token" ] || return 0
	command -v curl >/dev/null 2>&1 || fail "curl is required when downloading with a GitHub token"
	auth_headers="$tmp/auth-headers"
	(umask 077 && printf 'Authorization: Bearer %s\n' "$token" >"$auth_headers")
	unset token
}

detect_os() {
	case "$(uname -s)" in
	Darwin) echo darwin ;;
	Linux) echo linux ;;
	MINGW* | MSYS* | CYGWIN* | Windows_NT)
		fail "Windows is not supported by this script; download the zip from $releases_url" ;;
	*) fail "unsupported operating system: $(uname -s)" ;;
	esac
}

detect_arch() {
	case "$(uname -m)" in
	x86_64 | amd64) echo amd64 ;;
	aarch64 | arm64) echo arm64 ;;
	*) fail "unsupported architecture: $(uname -m)" ;;
	esac
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d ' ' -f 1
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | cut -d ' ' -f 1
	else
		fail "sha256sum or shasum is required to verify the download"
	fi
}

json_string() {
	sed -n "s/.*\"$1\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p" "$2" | head -n 1
}

asset_url() {
	tr ',{}' '\n\n\n' <"$2" | awk -v want="$1" '
		{ gsub(/^[[:space:]]+|[[:space:]]+$/, "") }
		/^"url"[[:space:]]*:/ && /\/releases\/assets\// { sub(/^"url"[[:space:]]*:[[:space:]]*"/, ""); sub(/".*/, ""); url = $0 }
		/^"name"[[:space:]]*:/ { sub(/^"name"[[:space:]]*:[[:space:]]*"/, ""); sub(/".*/, ""); if ($0 == want && url != "") { print url; exit } }
	'
}

requested_tag() {
	case "$LYNGBAK_VERSION" in
	v*) echo "$LYNGBAK_VERSION" ;;
	*) echo "v$LYNGBAK_VERSION" ;;
	esac
}

release_json() {
	if [ -n "${LYNGBAK_VERSION:-}" ]; then
		url="$api_url/tags/$(requested_tag)"
	else
		url="$api_url/latest"
	fi
	fetch "$url" "$tmp/release.json" || fail "cannot read the release from $url"
}

os=$(detect_os)
arch=$(detect_arch)

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

setup_auth

if [ -n "$auth_headers" ] || [ -z "${LYNGBAK_VERSION:-}" ]; then
	release_json
	tag=$(json_string tag_name "$tmp/release.json")
	[ -n "$tag" ] || fail "no release found at $api_url"
else
	tag=$(requested_tag)
fi
version=${tag#v}
archive="lyngbak_${version}_${os}_${arch}.tar.gz"

echo "Downloading lyngbak $tag for $os/$arch"
if [ -n "$auth_headers" ]; then
	for name in "$archive" checksums.txt; do
		url=$(asset_url "$name" "$tmp/release.json")
		[ -n "$url" ] || fail "release $tag has no asset $name"
		fetch "$url" "$tmp/$name" application/octet-stream || fail "download failed: $name from release $tag"
	done
else
	base="$releases_url/download/$tag"
	fetch "$base/$archive" "$tmp/$archive" || fail "download failed: $base/$archive"
	fetch "$base/checksums.txt" "$tmp/checksums.txt" || fail "download failed: $base/checksums.txt"
fi

expected=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
[ -n "$expected" ] || fail "$archive is not listed in checksums.txt"
actual=$(sha256_of "$tmp/$archive")
[ "$expected" = "$actual" ] || fail "checksum mismatch for $archive (expected $expected, got $actual); not installing"

tar -xzf "$tmp/$archive" -C "$tmp" lyngbak || fail "cannot extract lyngbak from $archive"

dir="${LYNGBAK_INSTALL_DIR:-/usr/local/bin}"
if ! { [ -d "$dir" ] && [ -w "$dir" ]; } && ! { [ ! -e "$dir" ] && mkdir -p "$dir" 2>/dev/null; }; then
	fallback="$HOME/.local/bin"
	echo "$dir is not writable; installing to $fallback"
	dir="$fallback"
	mkdir -p "$dir" || fail "cannot create $dir"
fi

target="$dir/lyngbak"
cp "$tmp/lyngbak" "$target.tmp.$$" || fail "cannot write to $dir"
chmod 0755 "$target.tmp.$$"
mv -f "$target.tmp.$$" "$target" || fail "cannot install $target"

echo "Installed $target"
case ":$PATH:" in
*":$dir:"*) ;;
*) echo "$dir is not on your PATH; add it, for example: export PATH=\"$dir:\$PATH\"" ;;
esac
"$target" version
