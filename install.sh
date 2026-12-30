#!/bin/sh
# Installs the newest agentchute-rex release into ~/.local/bin.
#
#   curl -fsSL https://raw.githubusercontent.com/AlexAvilov/agentchute-rex/main/install.sh | sh
#
# AGENTCHUTE_REX_VERSION=v0.1.0   install that release instead of the newest
# AGENTCHUTE_REX_INSTALL_DIR=DIR  install into DIR instead of ~/.local/bin
#
# The download is checked against the release's checksums.txt. Piping this
# script into sh still trusts this GitHub repository. Read it first if you like.

set -eu

fail() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

main() {
	repo="${AGENTCHUTE_REX_BASE_URL:-https://github.com/AlexAvilov/agentchute-rex}"
	dir="${AGENTCHUTE_REX_INSTALL_DIR:-$HOME/.local/bin}"
	version="${AGENTCHUTE_REX_VERSION:-}"

	case "$(uname -s)" in
		Darwin) os=darwin ;;
		Linux) os=linux ;;
		*) fail "agentchute-rex runs on macOS and Linux only" ;;
	esac
	case "$(uname -m)" in
		x86_64 | amd64) arch=amd64 ;;
		arm64 | aarch64) arch=arm64 ;;
		*) fail "unsupported processor: $(uname -m)" ;;
	esac
	for tool in curl tar mktemp awk; do
		command -v "$tool" > /dev/null 2>&1 || fail "missing $tool"
	done
	if command -v sha256sum > /dev/null 2>&1; then
		sum="sha256sum"
	elif command -v shasum > /dev/null 2>&1; then
		sum="shasum -a 256"
	else
		fail "missing sha256sum or shasum"
	fi
	case "$dir" in
		'' | *[:\"\$\`\\]* | *'
'*) fail "cannot install into a folder with that name: $dir" ;;
	esac
	[ ! -d "$dir/agentchute-rex" ] || fail "$dir/agentchute-rex is a folder, move it away first"

	if [ -z "$version" ]; then
		url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$repo/releases/latest") ||
			fail "cannot reach $repo/releases/latest"
		version=${url##*/}
	fi
	case "$version" in
		*[!abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-]*) fail "strange release name" ;;
		v[0-9]*) ;;
		*) fail "no release found (got \"$version\"). Build from source instead, see the README" ;;
	esac

	name="agentchute-rex_${os}_${arch}.tar.gz"
	tmp=$(mktemp -d)
	new=""
	trap 'rm -rf "$tmp" "$new"' EXIT
	curl -fsSL -o "$tmp/$name" "$repo/releases/download/$version/$name" ||
		fail "cannot download $name of $version"
	curl -fsSL -o "$tmp/checksums.txt" "$repo/releases/download/$version/checksums.txt" ||
		fail "cannot download checksums.txt of $version"

	want=$(awk -v n="$name" '$2 == n { print $1 }' "$tmp/checksums.txt")
	got=$($sum "$tmp/$name" | awk '{ print $1 }')
	[ -n "$want" ] && [ "$want" = "$got" ] || fail "checksum of $name does not match, nothing installed"

	tar -xzf "$tmp/$name" -C "$tmp" agentchute-rex
	mkdir -p "$dir" "$HOME/.config/rex"
	# Replace in one step, so a command that starts meanwhile finds a whole program.
	new=$(mktemp "$dir/.agentchute-rex.XXXXXXXX")
	cp "$tmp/agentchute-rex" "$new"
	chmod 755 "$new"
	mv -f "$new" "$dir/agentchute-rex"
	new=""

	printf 'Installed agentchute-rex %s in %s\n' "$version" "$dir"
	# shellcheck disable=SC2016
	case ":$PATH:" in
		*":$dir:"*) ;;
		*) printf 'Add it to your PATH, also in your shell startup file:\n  export PATH="%s:$PATH"\n' "$dir" ;;
	esac
	cat <<'NEXT'
Next:
  1. cd into your project and run:  agentchute-rex init
  2. Add this line to ~/.config/rex/init.lua, then run:  rex config reload
     local ok, err = pcall(dofile, os.getenv("HOME") .. "/.agentchute-rex/rex.lua"); if not ok then print(err) end
  3. Allow your agents to run agentchute-rex, then start them in that folder.
After an update, run agentchute-rex init in a team folder and rex config reload again.
Details: https://github.com/AlexAvilov/agentchute-rex#install
NEXT
}

main "$@"
