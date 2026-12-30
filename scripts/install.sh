#!/bin/sh
# Installs the mole client from its releases (this repository's on GitHub, unless the tower
# serving the script says they are elsewhere):
#
#   curl -fsSL <your tower>/install.sh | sh      (the tower fills in its own address)
#   curl -fsSL https://raw.githubusercontent.com/PacketStream-LLC/mole/main/scripts/install.sh | sh
#
# Puts mole in $MOLE_BIN_DIR (~/.local/bin), signs it in to the tower and keeps it running
# in the background with `mole daemon install`. Run it again to update in place. Windows has install.ps1. Flags go after `sh -s --`:
#   --tower URL   the tower to sign in to (or $MOLE_TOWER_URL)
set -eu

repo=PacketStream-LLC/mole
# A tower serves this script with its own address here.
default_tower=''
tower=${MOLE_TOWER_URL:-$default_tower}
bin_dir=${MOLE_BIN_DIR:-$HOME/.local/bin}

say() { printf '%s\n' "$@"; }
die() {
	say "mole: $*" >&2
	exit 1
}

while [ $# -gt 0 ]; do
	case $1 in
	--tower) [ $# -gt 1 ] || die "--tower needs a URL"; tower=$2; shift ;;
	--tower=*) tower=${1#--tower=} ;;
	*) die "unknown option $1" ;;
	esac
	shift
done

case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
MINGW* | MSYS* | CYGWIN* | Windows_NT)
	ps1=https://raw.githubusercontent.com/$repo/main/scripts/install.ps1
	[ -z "$tower" ] || ps1=${tower%/}/install.ps1
	die "Windows has its own installer; in PowerShell, run: irm $ps1 | iex" ;;
*) die "this script knows Linux and macOS; get mole for $(uname -s) from https://github.com/$repo/releases" ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) die "there is no build for $(uname -m); see https://github.com/$repo/releases" ;;
esac

if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL -o "$2" "$1"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -q -O "$2" "$1"; }
else
	die "needs curl or wget"
fi
if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d' ' -f1; }
else
	sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

asset=mole-$os-$arch
# A tower serves this script with where its releases are here, when not on GitHub.
download_base=''
base=${download_base:-https://github.com/$repo/releases/latest/download}
say "Downloading $asset"
fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS"
fetch "$base/$asset" "$tmp/$asset"
want=$(awk -v n="$asset" '$2 == n || $2 == "*" n { print $1 }' "$tmp/SHA256SUMS")
[ -n "$want" ] || die "the release's SHA256SUMS does not list $asset"
[ "$(sha256 "$tmp/$asset")" = "$want" ] || die "$asset does not match its SHA256SUMS entry; nothing was changed"

mkdir -p "$bin_dir"
had=
[ -e "$bin_dir/mole" ] && had=1
# Moved into place in one step, so a daemon running the old one keeps its file until it restarts.
cp "$tmp/$asset" "$bin_dir/.mole.new"
chmod 755 "$bin_dir/.mole.new"
mv -f "$bin_dir/.mole.new" "$bin_dir/mole"
say "Installed $("$bin_dir/mole" --version) in $bin_dir."
case ":$PATH:" in
*":$bin_dir:"*) ;;
*) say "$bin_dir is not on your PATH. Add this to your shell's profile:" "" "    export PATH=\"$bin_dir:\$PATH\"" "" ;;
esac

if [ -n "$had" ]; then
	say "This was an update: the sign-in is kept. A daemon already running keeps the old build until it restarts: mole daemon install restarts the background one."
	exit 0
fi
if [ -z "$tower" ]; then
	say "Next, sign it in:" "" "    mole login --tower URL   # URL: your tower's address"
	exit 0
fi
# Under curl | sh, stdin is the script: sign-in asks its questions on the terminal.
if (: </dev/tty) 2>/dev/null; then
	"$bin_dir/mole" login --tower "$tower" </dev/tty
else
	"$bin_dir/mole" login --tower "$tower"
fi || die "mole is installed, but signing in failed. Try again with: mole login --tower $tower"
"$bin_dir/mole" daemon install || die "mole is signed in, but could not be set up to run in the background. Run it yourself with: mole daemon"
