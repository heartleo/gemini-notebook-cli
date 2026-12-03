#!/bin/sh
# Install gemini-notebook-cli from a GitHub release on Linux or macOS.
#
#   curl -fsSL https://raw.githubusercontent.com/heartleo/gemini-notebook-cli/main/scripts/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/heartleo/gemini-notebook-cli/main/scripts/install.sh | sh -s -- --version v0.1.0
#
# Options (a flag wins over its environment variable):
#   --version TAG  GEMINI_NOTEBOOK_CLI_VERSION      release tag, default: latest
#   --dir DIR      GEMINI_NOTEBOOK_CLI_INSTALL_DIR  install directory, default: $HOME/.local/bin
#                  GEMINI_NOTEBOOK_CLI_BASE_URL     releases URL, default: the GitHub releases of the project
#
# The binary is checked against the SHA256SUMS.txt of the same release before
# it is installed. All work happens in main, called on the last line, so a
# download that is cut short runs nothing.

set -eu

REPO="heartleo/gemini-notebook-cli"
NAME="gemini-notebook-cli"

say() { printf '%s\n' "$*" >&2; }
die() { say "install: $*"; exit 1; }

usage() {
	cat <<'EOF'
Usage: install.sh [--version TAG] [--dir DIR]

  --version TAG  release to install, for example v0.1.0 (default: latest)
  --dir DIR      install directory (default: $HOME/.local/bin)

Environment: GEMINI_NOTEBOOK_CLI_VERSION, GEMINI_NOTEBOOK_CLI_INSTALL_DIR,
GEMINI_NOTEBOOK_CLI_BASE_URL.
EOF
}

detect_os() {
	case "$(uname -s)" in
	Linux) echo linux ;;
	Darwin) echo darwin ;;
	MINGW* | MSYS* | CYGWIN*) die "this is a Windows shell; run scripts/install.ps1 in PowerShell instead" ;;
	*) die "unsupported operating system: $(uname -s)" ;;
	esac
}

detect_arch() {
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "unsupported architecture: $(uname -m)" ;;
	esac
	# A shell running under Rosetta reports x86_64 on Apple silicon: use the native build.
	if [ "$1" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
		arch=arm64
	fi
	echo "$arch"
}

normalize_version() {
	if [ "$1" = latest ]; then
		echo latest
		return
	fi
	v=$1
	case "$v" in v*) ;; *) v=v$v ;; esac
	printf '%s' "$v" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.+-]+)?$' || die "invalid version: $1"
	echo "$v"
}

# HTTPS only; plain HTTP is accepted for a loopback test server. The authority is
# what lies between "://" and the first / ? or #. It may not carry user
# information (an @): "http://localhost:80@host" names host, not localhost.
check_base() {
	bad="GEMINI_NOTEBOOK_CLI_BASE_URL must be an https URL (http only for a loopback server): $1"
	case "$1" in
	https://* | http://*) ;;
	*) die "$bad" ;;
	esac
	rest=${1#*://}
	authority=${rest%%[/?#]*}
	case "$authority" in
	"" | *@*) die "$bad" ;;
	esac
	case "$1" in
	https://*) return 0 ;;
	esac
	case "$authority" in
	127.0.0.1 | localhost | "[::1]") ;;
	127.0.0.1:* | localhost:* | "[::1]":*)
		port=${authority##*:}
		case "$port" in
		"" | *[!0-9]*) die "$bad" ;;
		esac
		;;
	*) die "$bad" ;;
	esac
}

# curl follows a redirect from HTTPS to plain HTTP unless told not to, and then a
# network attacker could swap the binary and its checksum together. With an
# HTTPS base ($strict) redirects may only lead to HTTPS. A loopback test server
# is exempt. wget has no such control: 1.21.2 follows the redirect even with
# --https-only, so a machine that has only wget gets no protection here.
fetch() {
	if command -v curl >/dev/null 2>&1; then
		if [ -n "$strict" ]; then
			curl -fsSL --retry 3 --proto-redir =https -o "$2" "$1" || die "download failed: $1"
		else
			curl -fsSL --retry 3 -o "$2" "$1" || die "download failed: $1"
		fi
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1" || die "download failed: $1"
	else
		die "curl or wget is required"
	fi
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$1" | awk '{print $NF}'
	else
		die "sha256sum, shasum or openssl is required to verify the download"
	fi
}

main() {
	version=${GEMINI_NOTEBOOK_CLI_VERSION:-latest}
	dir=${GEMINI_NOTEBOOK_CLI_INSTALL_DIR:-}
	base=${GEMINI_NOTEBOOK_CLI_BASE_URL:-https://github.com/$REPO/releases}
	while [ $# -gt 0 ]; do
		case "$1" in
		--version)
			[ $# -ge 2 ] || die "--version needs a value"
			version=$2
			shift 2
			;;
		--dir)
			[ $# -ge 2 ] || die "--dir needs a value"
			dir=$2
			shift 2
			;;
		-h | --help)
			usage
			exit 0
			;;
		*) die "unknown option: $1 (try --help)" ;;
		esac
	done

	if [ -z "$dir" ]; then
		[ -n "${HOME:-}" ] || die "HOME is not set; pass --dir"
		dir=$HOME/.local/bin
	fi
	version=$(normalize_version "$version")
	base=${base%/}
	check_base "$base"
	strict=
	case "$base" in https://*) strict=1 ;; esac
	os=$(detect_os)
	arch=$(detect_arch "$os")
	asset=$NAME-$os-$arch
	if [ "$version" = latest ]; then
		url=$base/latest/download
	else
		url=$base/download/$version
	fi

	tmp=$(mktemp -d) || die "cannot create a temporary directory"
	stage=
	trap 'rm -rf "$tmp"; [ -z "$stage" ] || rm -f "$stage"' EXIT
	trap 'exit 1' HUP INT TERM

	# The binary and SHA256SUMS.txt are two requests. For "latest" a release
	# published between them pairs the files of two releases, so one mismatch
	# starts over; a pinned version cannot change, and a second mismatch fails.
	attempts=1
	[ "$version" != latest ] || attempts=2
	attempt=1
	while :; do
		say "Downloading $asset ($version)"
		fetch "$url/$asset" "$tmp/$asset"
		fetch "$url/SHA256SUMS.txt" "$tmp/SHA256SUMS.txt"

		want=$(awk -v n="$asset" '{ f = $2; sub(/^\*/, "", f); if (f == n) { print tolower($1); exit } }' "$tmp/SHA256SUMS.txt")
		[ -n "$want" ] || die "no checksum for $asset in SHA256SUMS.txt"
		got=$(sha256_of "$tmp/$asset" | tr 'A-F' 'a-f')
		if [ "$want" = "$got" ]; then
			break
		fi
		[ "$attempt" -lt "$attempts" ] || die "checksum mismatch for $asset: expected $want, got $got"
		say "Checksum mismatch; the latest release may have changed during the download. Trying once more."
		attempt=$((attempt + 1))
	done
	say "Checksum verified"

	mkdir -p "$dir" || die "cannot create $dir; pass --dir with a writable directory"
	dir=$(cd "$dir" && pwd)
	stage=$dir/.$NAME.$$
	cp "$tmp/$asset" "$stage" || die "cannot write to $dir; pass --dir with a writable directory"
	chmod 755 "$stage"
	mv -f "$stage" "$dir/$NAME" || die "cannot replace $dir/$NAME"
	stage=

	if out=$("$dir/$NAME" --version 2>&1); then
		say "Installed: $out"
	else
		say "warning: $dir/$NAME was installed but did not run: $out"
	fi
	case ":$PATH:" in
	*":$dir:"*) ;;
	*)
		say ""
		say "$dir is not on your PATH. Add it to your shell profile, for example:"
		say "  export PATH=\"$dir:\$PATH\""
		;;
	esac
	say "Run $NAME --help, then sign in as described in the Quick start of the README."
}

# A braced group is parsed to its closing brace before any of it runs. A bare
# last line `main "$@"` would run if the download stopped right after "main",
# with the arguments that followed it lost.
{
	main "$@"
}
