#!/bin/sh
# Installs (or updates) the masamong CLI and the masamongd service for the current user — no root.
#
#   ./install.sh                  from a clone: builds with Go; from a release archive: copies the binaries
#   ./install.sh --prefix DIR     install into DIR/bin (default: ~/.local)
#   ./install.sh --no-modify-path do not add the bin folder to the shell profile
#   ./install.sh --no-open        first installation: do not open the setup page even in a terminal
#   ./install.sh --app            macOS: also build ~/Applications/Masamong.app (needs a source checkout)
#   ./install.sh --no-app         macOS: do not add the small Masamong.app to ~/Applications
#   ./install.sh --uninstall      stop the service, turn off start at login, remove the binaries (data stays)
#
# Without Go and without prebuilt binaries next to this script it downloads the matching archive from
# the GitHub release (MASAMONG_VERSION=vX.Y.Z picks one; default: latest) and checks it against SHA256SUMS.
# Piped from the web (curl -fsSL …/install.sh | sh, options after `sh -s --`) it always downloads.
# Run this without sudo: Masamong installs in your own folder. (MASAMONG_ALLOW_ROOT=1 installs it for root.)
main() {
set -eu

# Run from a file, the script's folder may hold a release archive or a clone. Piped into a shell, $0 is the
# shell itself: there is no folder of ours, so look for nothing next to it.
here=""
case "$(basename -- "$0")" in
sh | bash | dash | ash | ksh | zsh | -sh | -bash) ;;
*) [ -f "$0" ] && here=$(cd "$(dirname "$0")" && pwd) ;;
esac

REPO="kim0040/masamong2"
prefix="${PREFIX:-$HOME/.local}"
modify_path=1
want_app=0
no_app=0
no_open=0
uninstall=0
while [ $# -gt 0 ]; do
	case "$1" in
	--prefix) prefix="$2"; shift ;;
	--prefix=*) prefix="${1#--prefix=}" ;;
	--no-modify-path) modify_path=0 ;;
	--no-open) no_open=1 ;;
	--no-app) no_app=1 ;;
	--app) want_app=1 ;;
	--uninstall) uninstall=1 ;;
	-h | --help)
		if [ -n "$here" ]; then
			awk 'NR > 1 { if ($0 !~ /^#/) exit; sub(/^# ?/, ""); print }' "$0"
		else echo "usage: see https://github.com/kim0040/masamong2/blob/main/install.sh"; fi
		exit 0 ;;
	*) echo "install.sh: unknown option $1 (see --help)" >&2; exit 2 ;;
	esac
	shift
done

say() { printf '%s\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }

have() { command -v "$1" >/dev/null 2>&1; }

download() { # address file
	if have curl; then curl -fsSL "$1" -o "$2"
	elif have wget; then wget -q -O "$2" "$1"
	else fetch -q -o "$2" "$1"; fi
}

# a value inside the files this script writes: a shell script, an AppleScript text, the Exec line of a menu entry
# (there a backslash counts twice and % has a meaning of its own)
shell_quote() { printf '%s\n' "$1" | sed "s/'/'\\\\''/g; s/^/'/; s/\$/'/"; }
applescript_escape() { printf '%s\n' "$1" | sed 's/[\\"]/\\&/g'; }
desktop_exec_escape() { printf '%s\n' "$1" | sed 's/[\\"`$]/\\&/g; s/\\/\\\\/g; s/%/%%/g'; }

# the lines of a shell profile that this script wrote for $bindir (ours), or all others (other)
mark="# added by masamong install.sh"
path_lines() {
	BINDIR="$bindir" MARK="$mark" awk -v want="$2" '{
		m = ENVIRON["MARK"]
		ours = index($0, ENVIRON["BINDIR"]) && substr($0, length($0) - length(m) + 1) == m
		if (ours == (want == "ours")) print
	}' "$1"
}
has_path_line() { [ -f "$1" ] && [ -n "$(path_lines "$1" ours)" ]; }

bindir="$prefix/bin"
docdir="$prefix/share/doc/masamong"
os=$(uname -s | tr '[:upper:]' '[:lower:]')
raw_arch=$(uname -m)
arch=$raw_arch
case "$arch" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
armv7l | armv7 | armv8l) arch=armv7 ;;
riscv64) arch=riscv64 ;;
armv6l) die "This computer's processor is too old for Masamong (Raspberry Pi 1, Zero and Zero W). A Raspberry Pi 2 or newer, or a Zero 2 W, works." ;;
*) die "unsupported CPU $arch (supported: amd64, arm64, armv7, riscv64)" ;;
esac
case "$os" in
darwin | linux | freebsd) ;;
*) die "unsupported system $os; on Windows use install.ps1" ;;
esac
if [ "$os" = darwin ] && [ "$raw_arch" = x86_64 ]; then
	if arm64_hint=$(sysctl -n hw.optional.arm64 2>/dev/null) && [ "$arm64_hint" = 1 ]; then
		arch=arm64
	fi
fi

desktop=0
if [ -z "${SSH_CONNECTION:-}" ]; then
	if [ "$os" = darwin ] || [ -n "${DISPLAY:-}" ] || [ -n "${WAYLAND_DISPLAY:-}" ]; then
		desktop=1
	fi
fi

first=0
if [ -e "$bindir/masamong" ]; then first=0; else first=1; fi
cli="$bindir/masamong"

# the app that ./install.sh --app builds holds programs of its own; the small one only opens those in $bindir
app="$HOME/Applications/Masamong.app"
app_programs=""
if [ -x "$app/Contents/MacOS/masamongd" ] && grep -qs "app.masamong.launcher" "$app/Contents/Info.plist"; then app_programs="$app/Contents/MacOS"; fi

if [ "$want_app" = 1 ]; then
	[ "$os" = darwin ] || die "--app is for macOS"
	[ -n "$here" ] && [ -x "$here/scripts/package-macos.sh" ] || die "--app needs a source checkout"
fi

if [ "$uninstall" != 1 ] && [ "${MASAMONG_ALLOW_ROOT:-}" != 1 ] && [ "$(id -u 2>/dev/null || true)" = 0 ] && [ -n "${SUDO_USER:-}" ] && [ "${SUDO_USER:-}" != root ]; then
	# an update of what was installed for root goes on; sudo on a Mac meets the programs of the person
	if [ "$first" = 1 ] || [ "$(ls -ldn "$bindir/masamong" 2>/dev/null | awk '{ print $3 }')" != 0 ]; then
		die "Run this without sudo. Masamong goes into your own user folder and needs no administrator rights. (To install it for the root account on purpose: MASAMONG_ALLOW_ROOT=1)"
	fi
fi

# what the installed program knows of the service: running, no-console (it runs with its console turned off, so
# commands cannot reach it), starting, stopped, or unknown. A second bot is named with --data-root DIR.
service_state() {
	case "$("$cli" "$@" status --output json 2>/dev/null </dev/null || true)" in
	*'"console":false'*) echo no-console ;;
	*'"running":true'*) echo running ;;
	*'"starting":true'*) echo starting ;;
	*'"starting":false'*) echo stopped ;;
	*) echo unknown ;; # an older version calls a service that is still starting "not running"
	esac
}

# the data folder of the usual bot, the one that needs no --data-root
usual_data() { "$cli" status --output json 2>/dev/null | sed -n 's/.*"data_root"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1; }

# the folder of the Masamong that runs the service, when that is one in another folder
other_folder() {
	pid=$("$cli" status --output json 2>/dev/null | sed -n 's/.*"pid"[[:space:]]*:[[:space:]]*\([1-9][0-9]*\).*/\1/p' | head -1)
	[ -n "$pid" ] || return 0
	if [ "$os" = linux ]; then exe=$(readlink "/proc/$pid/exe" 2>/dev/null | sed 's/ (deleted)$//') # its ps may lack -p
	else exe=$(LC_ALL=en_US.UTF-8 ps -ww -o args= -p "$pid" 2>/dev/null | sed 's| --.*||'); fi
	case "$exe" in /*/masamongd) ;; *) return 0 ;; esac
	if [ -x "$exe" ] && [ ! "$exe" -ef "$bindir/masamongd" ]; then dirname -- "$exe"; fi
}

# the data folders of the other bots that run from $bindir (masamong --data-root DIR …), one a line
other_bots() { # ps writes a Korean folder as M-kM-4M-… unless the language is a UTF-8 one
	usual=$(usual_data)
	real=$(cd "$bindir" 2>/dev/null && pwd -P) || return 0
	if [ "$os" = linux ]; then
		ls -l /proc/[0-9]*/exe 2>/dev/null | sed -n 's|.*/proc/\([0-9]*\)/exe -> \(/.*\)$|\1 \2|p' | while read -r pid exe; do
			[ "${exe% (deleted)}" = "$real/masamongd" ] || continue
			root=$({ tr '\0' '\n' <"/proc/$pid/cmdline" | sed -n 's/^--data-root=//p; /^--data-root$/{n;p;}'; } 2>/dev/null)
			case "$root" in
			"") ;;
			/*) printf '%s\n' "$root" ;;
			*) printf '%s\n' "$(readlink "/proc/$pid/cwd" 2>/dev/null)/$root" ;;
			esac
		done
	else
		LC_ALL=en_US.UTF-8 ps -A -ww -o args= 2>/dev/null | A="$bindir/masamongd --" B="$real/masamongd --" awk '
			index($0, ENVIRON["A"]) == 1 || index($0, ENVIRON["B"]) == 1 {
				if (!match($0, / --data-root[ =]/)) next
				root = substr($0, RSTART + RLENGTH)
				sub(/ --.*/, "", root)
				print root
			}'
	fi | sort -u | while IFS= read -r root; do [ "$root" = "$usual" ] || printf '%s\n' "$root"; done
}

# whether a bot can be reached by the name of its data folder: not when it was started with a relative path elsewhere
reachable() { case "$1" in /*) [ -d "$1" ] ;; *) return 1 ;; esac; }

# stops a bot and what starts it at login. One that goes on running needs its programs: then nothing is removed.
end_bot() { # nothing for the usual one, or --data-root DIR
	"$cli" "$@" autostart off --output json >/dev/null 2>&1 </dev/null || true
	"$cli" "$@" stop --output json >/dev/null 2>&1 </dev/null || true
	case "$(service_state "$@")" in
	running | starting | no-console)
		die "the service${2:+ of $2} is still running, so nothing was removed. Stop it where it was started (masamong${2:+ --data-root \"$2\"} stop, its service manager such as systemctl, or Ctrl+C in its terminal), then run this again" ;;
	esac
}

if [ "$uninstall" = 1 ]; then
	have_program=0
	if [ -e "$bindir/masamong" ] || [ -e "$bindir/masamongd" ]; then have_program=1; fi
	if [ ! -x "$cli" ] && [ -n "$app_programs" ]; then cli="$app_programs/masamong"; fi
	data_root="" other="" bots=""
	if [ -x "$cli" ]; then
		data_root=$(usual_data)
		other=$(other_folder)
		if [ -n "$other" ]; then say "The bot goes on running from $other."; fi
	fi
	if [ -x "$bindir/masamong" ]; then
		bots=$(other_bots)
		while IFS= read -r root; do
			[ -n "$root" ] || continue
			reachable "$root" || die "the bot that was started with --data-root $root is still running, so nothing was removed. Stop it in the folder where you started it (masamong --data-root \"$root\" stop), then run this again"
			end_bot --data-root "$root"
			say "stopped the bot whose data is in $root (the data stays)"
		done <<BOTS
$bots
BOTS
		if [ -z "$other" ]; then end_bot; fi
	fi
	if [ "$have_program" = 1 ]; then
		rm -f "$bindir/masamong" "$bindir/masamongd"
		rm -rf "$docdir"
		say "removed masamong from $bindir"
	else
		say "Nothing to remove in $bindir."
	fi
	# what starts it at login, for a bot that does not run now, and what opens it from a desktop: only what names the
	# programs that are gone
	config="${XDG_CONFIG_HOME:-$HOME/.config}"
	real=$(cd "$bindir" 2>/dev/null && pwd -P) || real=$bindir
	for entry in "$HOME"/Library/LaunchAgents/app.masamong.*.plist "$config"/autostart/masamong-*.desktop \
		"$config"/systemd/user/default.target.wants/masamong-*.service "$config"/systemd/user/masamong-*.service; do
		if grep -qsF -e "$bindir/masamong" -e "$real/masamong" "$entry"; then rm -f "$entry"; fi
	done
	entry="$HOME/.local/share/applications/masamong.desktop"
	if grep -qsF "$(desktop_exec_escape "$bindir/masamong")" "$entry" || grep -qsx "Exec=masamong open" "$entry"; then
		rm -f "$entry" "$HOME/.local/share/icons/hicolor/512x512/apps/masamong.png"
	fi
	if [ -n "$app_programs" ] && [ -n "$other" ] && [ "$other" -ef "$app_programs" ]; then
		say "  $app was kept for it. To remove it too, end the bot and run this again:"
		say "  \"$app_programs/masamong\" autostart off; \"$app_programs/masamong\" stop"
	elif grep -qs "app.masamong.launcher" "$app/Contents/Info.plist"; then
		if ! grep -qs "^bindir=" "$app/Contents/MacOS/launch" || grep -qsxF "bindir=$(shell_quote "$bindir")" "$app/Contents/MacOS/launch"; then rm -rf "$app"; fi
	fi
	for rc in "${ZDOTDIR:-$HOME}/.zshrc" "$HOME/.zshrc" "$HOME/.bash_profile" "$HOME/.bashrc" "$HOME/.profile"; do
		has_path_line "$rc" || continue
		rest=$(path_lines "$rc" other; printf x) # x keeps the empty lines at the end
		printf '%s' "${rest%x}" 2>/dev/null >"$rc" || say "$rc still has a line that ends with: $mark"
	done
	if [ -n "$data_root" ]; then
		say "Your data folder was kept: $data_root"
		say "  Your backups are inside it. Delete it only when you do not need them any more."
	else
		say "Your data folder and the backups inside it were kept."
	fi
	exit 0
fi

tmp=$(mktemp -d)
app_tmp=""
trap 'rm -rf "$tmp"; [ -z "$app_tmp" ] || rm -rf "$app_tmp"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
# the new programs are tried before they go in place, and some servers run nothing from the folder for temporary files
printf '#!/bin/sh\n' >"$tmp/try" && chmod 755 "$tmp/try"
if ! "$tmp/try" 2>/dev/null; then
	rm -rf "$tmp"
	tmp=$(mktemp -d "$HOME/.masamong-install.XXXXXX") || die "cannot write to $HOME"
fi

# Find a file next to the script or inside the release archive unpacked under $tmp.
locate() {
	if [ -n "$here" ] && [ -f "$here/$1" ]; then
		printf '%s\n' "$here/$1"
		return 0
	fi
	find "$tmp" -type f -name "$(basename -- "$1")" 2>/dev/null | head -1
}

# 1) a release archive ships the binaries next to this script
if [ -n "$here" ] && [ -x "$here/masamong" ] && [ -x "$here/masamongd" ] && [ ! -f "$here/go.mod" ]; then
	say "installing the prebuilt binaries from $here"
	cp "$here/masamong" "$here/masamongd" "$tmp/"
# 2) a source checkout builds with Go
elif [ -n "$here" ] && [ -f "$here/go.mod" ] && have go; then
	need=$(sed -n 's/^go \([0-9][0-9.]*\).*/\1/p' "$here/go.mod")
	have_go=$(go env GOVERSION | sed 's/^go//')
	if [ "$(printf '%s\n%s\n' "$need" "$have_go" | sort -t. -k1,1n -k2,2n -k3,3n | head -1)" != "$need" ]; then
		die "Go $need or newer is needed (found $have_go). Update Go (https://go.dev/dl/) or use a release archive."
	fi
	version=$(git -C "$here" describe --tags --always --dirty 2>/dev/null || echo dev)
	ldflags="-s -w -X masamong/internal/application.Version=$version"
	cgo=0
	# the macOS menu bar icon needs cgo (Xcode command line tools); without them the build has no icon
	if [ "$os" = darwin ] && xcrun --find clang >/dev/null 2>&1; then cgo=1; fi
	if [ "$os" = darwin ] && [ "$cgo" = 0 ]; then
		say "note: no Xcode command line tools (xcode-select --install); building without the menu bar icon"
	fi
	say "building masamong $version with $(go env GOVERSION)…"
	(cd "$here" && CGO_ENABLED=$cgo go build -trimpath -ldflags "$ldflags" -o "$tmp/masamong" ./cmd/masamong) || die "go build failed (see above)"
	(cd "$here" && CGO_ENABLED=$cgo go build -trimpath -ldflags "$ldflags" -o "$tmp/masamongd" ./cmd/masamongd) || die "go build failed (see above)"
# 3) otherwise download the release for this computer
else
	tag="${MASAMONG_VERSION:-latest}"
	name="masamong_${os}_${arch}.tar.gz"
	if [ "$tag" = latest ]; then
		base="https://github.com/$REPO/releases/latest/download"
	else
		base="https://github.com/$REPO/releases/download/$tag"
	fi
	have curl || have wget || have fetch || die "This needs curl or wget. On Debian, Ubuntu and Raspberry Pi OS: sudo apt install curl"
	failed="The download did not work. Check the internet connection and run the same line again. If it keeps failing, see https://github.com/$REPO/releases"
	say "Downloading Masamong for $os/${arch}…"
	download "$base/$name" "$tmp/$name" || die "$failed"
	# the same check install.ps1 makes: the archive must match the release's SHA256SUMS
	download "$base/SHA256SUMS" "$tmp/SHA256SUMS" || die "$failed"
	want=$(awk -v n="$name" '$2 == n || $2 == "*" n { print tolower($1); exit }' "$tmp/SHA256SUMS")
	[ -n "$want" ] || die "SHA256SUMS has no checksum for $name"
	if have sha256sum; then
		got=$(sha256sum "$tmp/$name" | awk '{ print tolower($1) }')
	elif have shasum; then
		got=$(shasum -a 256 "$tmp/$name" | awk '{ print tolower($1) }')
	elif have sha256; then
		got=$(sha256 -q "$tmp/$name" | tr '[:upper:]' '[:lower:]')
	else
		die "no SHA-256 tool (sha256sum, shasum or sha256) to check the download"
	fi
	[ "$got" = "$want" ] || die "checksum mismatch for $name: the download is damaged or not the published file"
	say "The download is complete and unchanged."
	tar -xzf "$tmp/$name" -C "$tmp" || die "the archive is damaged"
	for b in masamong masamongd; do
		found=$(find "$tmp" -type f -name "$b" | head -1)
		[ -n "$found" ] || die "the archive has no $b"
		[ "$found" = "$tmp/$b" ] || mv "$found" "$tmp/$b"
	done
fi

if [ "$os" = darwin ]; then
	# downloaded files carry a quarantine flag that makes macOS refuse to run them
	xattr -d com.apple.quarantine "$tmp/masamong" "$tmp/masamongd" 2>/dev/null || true
fi

# asked with a data folder that does not exist: an older release opens the default one for this question,
# and a program that is not installed yet must not migrate the live database
if ! MASAMONG_DATA_ROOT="$tmp/no-data" "$tmp/masamong" version --output json >/dev/null 2>"$tmp/version.err"; then
	first_err=$(sed -n '1p' "$tmp/version.err" 2>/dev/null || true)
	if [ -n "$first_err" ]; then
		problem="the new masamong does not run on this computer
$first_err"
	else
		problem="the new masamong does not run on this computer"
	fi
	die "$problem"
fi

# an update keeps the running service alive: new files replace the old ones by rename, then it restarts
service=stopped
if [ -x "$bindir/masamong" ]; then service=$(service_state); fi
mkdir -p "$bindir" || die "cannot create $bindir"
for b in masamong masamongd; do
	chmod 755 "$tmp/$b"
	cp "$tmp/$b" "$bindir/.$b.new" || die "cannot write to $bindir"
	mv -f "$bindir/.$b.new" "$bindir/$b"
done
if [ "$os" = darwin ]; then
	# downloaded files carry a quarantine flag that makes macOS refuse to run them
	xattr -d com.apple.quarantine "$bindir/masamong" "$bindir/masamongd" 2>/dev/null || true
fi
say "installed $bindir/masamong and $bindir/masamongd"

# Keep the license terms beside user installations. A downloaded archive is
# unpacked under $tmp, while source and manually extracted archives use $here.
mkdir -p "$docdir"
for notice in LICENSE THIRD_PARTY_NOTICES.md THIRD_PARTY_LICENSES.txt; do
	source_file=$(locate "$notice")
	[ -n "$source_file" ] && [ -f "$source_file" ] && cp "$source_file" "$docdir/$notice"
done

if [ "$service" = unknown ]; then service=$(service_state); fi # the new version can tell
case "$service" in
running | starting | no-console)
	other=$(other_folder)
	if [ -n "$other" ]; then service=other; fi ;;
esac
case "$service" in
other) say "The bot goes on running from $other." ;;
running)
	"$bindir/masamong" restart --output json >/dev/null 2>&1 && say "restarted the running service with the new version" ||
		say "the service is still running the old version: run 'masamong restart'" ;;
starting) say "the service is still starting with the old version: run 'masamong restart' once it is up" ;;
no-console) say "the service is still running the old version, and its console is turned off: restart it where it was started (its service manager, for example systemctl, or Ctrl+C in its terminal)" ;;
esac
bots=""
if [ "$first" = 0 ]; then bots=$(other_bots); fi
while IFS= read -r root; do
	[ -n "$root" ] || continue
	if ! reachable "$root"; then
		say "the bot that was started with --data-root $root is still running the old version: restart it in the folder where you started it"
	elif "$cli" --data-root "$root" restart --output json >/dev/null 2>&1 </dev/null; then
		say "restarted the bot whose data is in $root with the new version"
	else
		say "the bot whose data is in $root is still running the old version: run 'masamong --data-root \"$root\" restart'"
	fi
done <<BOTS
$bots
BOTS

# desktop entries: a Linux desktop gets a launcher, macOS can get Masamong.app
if [ "$os" = linux ] && [ "$desktop" = 1 ]; then
	desktop_src=$(locate packaging/linux/masamong.desktop)
	if [ -n "$desktop_src" ]; then
		exec_esc=$(desktop_exec_escape "$bindir/masamong")
		mkdir -p "$HOME/.local/share/applications" "$HOME/.local/share/icons/hicolor/512x512/apps"
		EXEC_LINE="Exec=\"$exec_esc\" open" awk 'BEGIN { line = ENVIRON["EXEC_LINE"] } /^Exec=/ { print line; next } { print }' "$desktop_src" >"$HOME/.local/share/applications/masamong.desktop"
		icon_src=$(locate assets/brand/app/app-icon-linux-512.png)
		if [ -n "$icon_src" ] && [ -f "$icon_src" ]; then
			cp "$icon_src" "$HOME/.local/share/icons/hicolor/512x512/apps/masamong.png"
		fi
		say "Masamong is in your applications menu."
	fi
fi
apps_dir="$HOME/Applications"
if [ "$os" = darwin ] && { [ "$want_app" = 1 ] || [ "$no_app" != 1 ]; }; then
	if [ -e "$app" ] && ! grep -qs "app.masamong.launcher" "$app/Contents/Info.plist"; then
		say "$app was not made by Masamong, so it was left untouched."
	elif [ "$want_app" = 1 ]; then
		# built beside the old one: a build that fails leaves the old app, from which the bot may run
		mkdir -p "$apps_dir"
		app_tmp=$(mktemp -d "$apps_dir/.Masamong.app.XXXXXX") || die "cannot write $app"
		"$here/scripts/package-macos.sh" "$app_tmp" >/dev/null || die "the app could not be built (see above)"
		rm -rf "$app" && mv "$app_tmp/Masamong.app" "$app" || die "cannot replace $app"
		say "built $app"
		if [ "$service" = other ] && [ "$other" -ef "$app/Contents/MacOS" ]; then
			"$app/Contents/MacOS/masamong" restart --output json >/dev/null 2>&1 && say "restarted the bot that runs from it" ||
				say "the bot that runs from it still has the old version: run '\"$app/Contents/MacOS/masamong\" restart'"
		fi
	elif [ -n "$app_programs" ]; then
		say "$app holds programs of its own and was left as it is. To update it, run ./install.sh --app in the source folder."
	else
		mkdir -p "$apps_dir"
		app_tmp=$(mktemp -d "$apps_dir/.Masamong.app.XXXXXX") || die "cannot write $app"
		chmod 755 "$app_tmp" || die "cannot write $app"
		mkdir -p "$app_tmp/Contents/MacOS"
		icon_src=$(locate assets/brand/app/app-icon.icns)
		if [ -n "$icon_src" ] && [ -f "$icon_src" ]; then
			mkdir -p "$app_tmp/Contents/Resources"
			cp "$icon_src" "$app_tmp/Contents/Resources/app-icon.icns" || die "cannot write $app"
		fi
		cat > "$app_tmp/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key><string>Masamong</string>
  <key>CFBundleDisplayName</key><string>마사몽</string>
  <key>CFBundleIdentifier</key><string>app.masamong.launcher</string>
  <key>CFBundleExecutable</key><string>launch</string>
  <key>CFBundleIconFile</key><string>app-icon</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>LSUIElement</key><true/>
</dict>
</plist>
PLIST
		bindir_sq=$(shell_quote "$bindir")
		dialog() { shell_quote "display dialog \"$(applescript_escape "$1")\" buttons {\"OK\"} default button \"OK\" with icon caution"; }
		launch="$app_tmp/Contents/MacOS/launch"
		{
			printf '%s\n' '#!/bin/sh'
			printf 'bindir=%s\n' "$bindir_sq"
			printf '%s\n' 'if [ ! -x "$bindir/masamong" ]; then'
			printf '  osascript -e %s >/dev/null 2>&1\n' "$(dialog "Masamong is no longer in $bindir. Install it again: https://github.com/kim0040/masamong2#quick-install")"
			printf '%s\n' '  exit 1'
			printf '%s\n' 'elif ! "$bindir/masamong" open --output json >/dev/null 2>&1; then'
			printf '  osascript -e %s >/dev/null 2>&1\n' "$(dialog "Masamong could not open its console. In Terminal, run: $bindir/masamong doctor")"
			printf '%s\n' '  exit 1'
			printf '%s\n' 'fi'
		} >"$launch" || die "cannot write $app"
		chmod 755 "$launch" || die "cannot write $app"
		if [ -e "$app" ]; then rm -rf "$app" || die "cannot replace $app"; fi
		mv "$app_tmp" "$app" || die "cannot write $app"
		app_tmp=""
		say "Masamong is in the Applications folder of your home folder. Click it to open the console."
	fi
fi

on_path=0
case ":$PATH:" in *":$bindir:"*) on_path=1 ;; esac
if [ "$on_path" = 0 ]; then
	line="export PATH=\"$bindir:\$PATH\""
	case "${SHELL:-}" in
	*/zsh) rc="${ZDOTDIR:-$HOME}/.zshrc" ;;
	*/bash) if [ "$os" = darwin ]; then rc="$HOME/.bash_profile"; else rc="$HOME/.bashrc"; fi ;;
	*/fish) rc="" ; line="fish_add_path $bindir" ;;
	*) rc="$HOME/.profile" ;;
	esac
	if [ "$modify_path" = 1 ] && [ -n "$rc" ]; then
		if has_path_line "$rc"; then
			say "$bindir is on your PATH in new terminal windows."
		elif printf '\n%s  %s\n' "$line" "$mark" 2>/dev/null >>"$rc"; then
			say "added $bindir to PATH in $rc — open a new terminal (or run: $line)"
		else
			say "$rc cannot be written. To use masamong without its folder, add this line to it: $line"
		fi
	else
		say "$bindir is not on your PATH. Add it with: $line"
	fi
fi
if [ "$on_path" = 1 ]; then
	cmd="masamong"
else
	case "$bindir/masamong" in
	*" "*) cmd="\"$bindir/masamong\"" ;;
	*) cmd="$bindir/masamong" ;;
	esac
fi

if [ "$first" = 0 ]; then
	say ""
	say "Next:"
	say "  Open the console:   $cmd open"
	if [ "$on_path" = 0 ]; then
		say "  In a new terminal window, masamong open is enough."
	fi
	exit 0
fi

say ""
say "Masamong is installed."
say ""
say "Next:"
if [ "$desktop" = 1 ]; then
	say "  Open the setup page:       $cmd open"
	if [ "$on_path" = 0 ]; then
		say "  In a new terminal window:  masamong open"
	fi
	say "  Start it when you log in:  $cmd autostart on"
	if [ -t 1 ] && [ "$no_open" != 1 ] && [ -z "${MASAMONG_NO_BROWSER:-}" ]; then
		say ""
		say "The setup page opens in your browser now. You can close this window afterwards: the bot keeps running."
		"$bindir/masamong" open </dev/null || say "The setup page did not open. Run: $cmd open"
	fi
else
	user=$(id -un 2>/dev/null || printf '%s' "${USER:-}")
	addr="" port=""
	if [ -n "${SSH_CONNECTION:-}" ]; then
		addr=$(printf '%s\n' "$SSH_CONNECTION" | awk '{ print $3 }')
		port=$(printf '%s\n' "$SSH_CONNECTION" | awk '$4 != "" && $4 != 22 { print "-p " $4 " " }')
	fi
	if [ -z "$addr" ]; then addr=$(hostname 2>/dev/null || uname -n 2>/dev/null || true); fi
	say "  1. Start it:                              $cmd start"
	if [ "$os" = darwin ]; then
		say "  2. Start it at every login to this Mac:   $cmd autostart on"
		next_no=3
	elif have systemctl; then
		say "  2. Start it again after a restart:        $cmd autostart on"
		next_no=3
	else
		say "  2. Start it again after a restart: run crontab -e and add the line  @reboot $bindir/masamong start"
		next_no=3
	fi
	say "  $next_no. On your own computer, with Masamong installed there too (after the @: the address you use for ssh):"
	say "                                            masamong connect $port$user@$addr"
fi
}

main "$@"
