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

# A quick, read-only look for classic AgentChute under home, four folders
# deep. Prints one line for each find: "p PATH" for a folder with its
# instructions or hooks (PATH from home, "." is home), "x" for such a folder
# whose name is not safe to print, "u" for hooks that serve every project,
# "m" when the look stopped early. Classic's own dry run is the full check.
classic_scan() (
	LC_ALL=C
	export LC_ALL
	enroll='^[[:space:]]*<!-- agentchute-enrollment v[0-9][0-9]* begin -->[[:space:]]*$'
	nl=$(printf '\nx') && nl=${nl%x}
	# shellcheck disable=SC2016
	hooks='(\$\{AGENTCHUTE_BIN:-agentchute\}|\$AGENTCHUTE_BIN|(^|[^A-Za-z0-9_/{-])agentchute)[[:space:]]+(ack|boot|check|doctor|gate|guard|identity|pending|self-check|status|turn-end)([^a-z0-9-]|$)'
	# A plain file, not a link, whose first megabyte matches.
	has() {
		[ -f "$1" ] && [ ! -L "$1" ] && head -c 1048576 "$1" 2> /dev/null | grep -Eq -- "$2"
	}
	cd -P -- "${HOME:-/}" 2> /dev/null || exit 0
	[ "$(pwd -P)" != / ] || exit 0
	for f in .claude/settings.json .codex/hooks.json .gemini/settings.json .agents/hooks.json .muse/hooks.json; do
		if [ ! -L "${f%/*}" ] && has "$f" "$hooks"; then
			echo u
			break
		fi
	done
	# A name with a line break would come out of find as several paths: skip those.
	find . -xdev -maxdepth 4 \
		\( -name "*$nl*" -o -name '.?*' -o -name Library -o -name node_modules -o -name Pictures \
		-o -name Music -o -name Movies -o -name Applications \) -prune -o \
		-type d -print 2> /dev/null | {
		n=0
		while IFS= read -r d; do
			n=$((n + 1))
			if [ "$n" -gt 20000 ]; then
				echo m
				break
			fi
			hit=""
			# A pattern finds the name only in this letter case, also on a disk that ignores case.
			for pat in '[A]GENTS.md' '[C]LAUDE.md' '[G]EMINI.md' '[C]ODEX.md' '[G]ROK.md'; do
				# shellcheck disable=SC2231
				for g in "$d"/$pat; do
					if [ "$g" != "$d/$pat" ] && has "$g" "$enroll"; then
						hit=1
					fi
				done
				[ -z "$hit" ] || break
			done
			# Hooks in home itself serve every project: reported above.
			if [ -z "$hit" ] && [ "$d" != . ]; then
				for f in .claude/settings.json .codex/hooks.json .gemini/settings.json .agents/hooks.json .muse/hooks.json; do
					if [ ! -L "$d/${f%/*}" ] && has "$d/$f" "$hooks"; then
						hit=1
						break
					fi
				done
			fi
			[ -n "$hit" ] || continue
			case "$d" in
				.) echo "p ." ;;
				*[!A-Za-z0-9\ ._/+@%,:=-]*) echo x ;;
				*) printf 'p %s\n' "${d#./}" ;;
			esac
		done
	}
)

# Classic AgentChute wakes agents with the same line and sends them to its
# own inbox, so it must be out of a folder before a team starts there.
warn_classic() {
	found="$1/classic"
	classic_scan > "$found" 2> /dev/null || true
	folders=$(grep -c '^p ' "$found") || true
	odd=$(grep -c '^x$' "$found") || true
	if [ "$folders" -eq 0 ] && [ "$odd" -eq 0 ]; then
		if grep -q '^u$' "$found"; then
			cat <<'CLASSIC'
Warning: classic AgentChute hooks may still be in your home folder's agent
settings. They run in every folder: where classic is set up they serve its
own inbox, elsewhere they only fail with an error. Take classic off this
machine in a normal terminal, not inside an agent (this stops all its agents):
  agentchute uninstall
That needs AgentChute 1.9.0 or newer. To get it without setting up a folder:
  curl -fsSL https://raw.githubusercontent.com/AlexAvilov/agentchute/main/install.sh | sh -s -- --no-setup
(It ends by telling you to run agentchute setup. Do not.)
More: https://github.com/AlexAvilov/agentchute-rex#switching-from-agentchute

CLASSIC
		elif command -v agentchute > /dev/null 2>&1; then
			printf 'Note: classic AgentChute is also installed. Do not use both in one folder.\n'
			printf 'To take it off this machine (this stops all its agents):  agentchute uninstall\n\n'
		fi
		if grep -q '^m$' "$found"; then
			printf 'Note: your home folder is large, so the look for folders with classic\n'
			printf 'AgentChute stopped early. If you have used it, check with its own dry run:\n'
			printf '  agentchute uninstall --dry-run\n\n'
		fi
		return 0
	fi
	cat <<'CLASSIC'
Warning: classic AgentChute may still be set up on this machine. It wakes
agents with the same line and sends them to its own inbox, so take it out
before you start a team in one of the folders below or in a folder inside one.
First get AgentChute 1.9.3 or newer (agentchute --version shows yours). This
installs it without setting up a folder:
  curl -fsSL https://raw.githubusercontent.com/AlexAvilov/agentchute/main/install.sh | sh -s -- --no-setup
(It ends by telling you to run agentchute setup. Do not.)
Then, in a normal terminal, not inside an agent, see what it would change:
  agentchute uninstall --dry-run
Take it out of each folder (it shows its plan and asks first):
CLASSIC
	# shellcheck disable=SC2016
	grep '^p ' "$found" | sort -u | awk 'NR <= 20 { d = substr($0, 3); print "  agentchute remove --control-repo \"$HOME" (d == "." ? "" : "/" d) "\"" }'
	[ "$folders" -le 20 ] || printf '  and %s more folders\n' "$((folders - 20))"
	[ "$odd" -eq 0 ] || printf '  and %s with a name that cannot be shown here\n' "$odd"
	cat <<'CLASSIC'
Last, the program itself and its hooks in your home folder's settings (this
stops all classic agents on this machine):
  agentchute uninstall
CLASSIC
	! grep -q '^m$' "$found" || printf 'Your home folder is large, so this look stopped early.\n'
	cat <<'CLASSIC'
This was a quick look. The dry run above looks closer, but also only in your
home folder, four folders deep, and where classic agents are running. For a
folder elsewhere, run the remove line with its path. More:
  https://github.com/AlexAvilov/agentchute-rex#switching-from-agentchute

CLASSIC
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
	trap 'rm -rf "$tmp" ${new:+"$new"}' EXIT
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
	warn_classic "$tmp" || true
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
