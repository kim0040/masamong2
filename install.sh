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
			awk 'NR > 1 { if ($0 !~ /^#/) exit; sub(/^# ?/, ""); print }' "$0" </dev/null
		else echo "usage: see https://github.com/kim0040/masamong2/blob/main/install.sh"; fi
		exit 0 ;;
	*) echo "install.sh: unknown option $1 (see --help)" >&2; exit 2 ;;
	esac
	shift
done

say() { printf '%s\n' "$*"; }
die() { printf 'install.sh: %s\n' "$*" >&2; exit 1; }

# Look for an executable on PATH ourselves. `command -v fetch` would also name the function below.
have() {
	old_ifs=$IFS
	IFS=:
	found=1
	for dir in $PATH; do
		[ -n "$dir" ] || dir=.
		if [ -f "$dir/$1" ] && [ -x "$dir/$1" ]; then found=0; break; fi
	done
	IFS=$old_ifs
	return $found
}

fetch() {
	if have curl; then
		command curl -fsSL "$1" -o "$2" </dev/null
	elif have wget; then
		command wget -q -O "$2" "$1" </dev/null
	elif have fetch; then
		command fetch -q -o "$2" "$1" </dev/null
	else
		die "This needs curl or wget. On Debian, Ubuntu and Raspberry Pi OS: sudo apt install curl"
	fi
}

shell_quote() {
	STR="$1" awk 'BEGIN {
		s = ENVIRON["STR"]; out = "\047"
		for (i = 1; i <= length(s); i++) {
			c = substr(s, i, 1)
			if (c == "\047") out = out "\047\\\047\047"
			else out = out c
		}
		print out "\047"
	}' </dev/null
}

xml_escape() {
	STR="$1" awk 'BEGIN {
		s = ENVIRON["STR"]; out = ""
		for (i = 1; i <= length(s); i++) {
			c = substr(s, i, 1)
			if (c == "&") out = out "&amp;"
			else if (c == "<") out = out "&lt;"
			else if (c == ">") out = out "&gt;"
			else if (c == "\"") out = out "&quot;"
			else if (c == "\047") out = out "&apos;"
			else out = out c
		}
		print out
	}' </dev/null
}

applescript_escape() {
	STR="$1" awk 'BEGIN {
		s = ENVIRON["STR"]; out = ""
		for (i = 1; i <= length(s); i++) {
			c = substr(s, i, 1)
			if (c == "\\" || c == "\"") out = out "\\" c
			else out = out c
		}
		print out
	}' </dev/null
}

desktop_exec_escape() {
	STR="$1" awk 'BEGIN {
		s = ENVIRON["STR"]; out = ""
		for (i = 1; i <= length(s); i++) {
			c = substr(s, i, 1)
			if (c == "\\" || c == "\"" || c == "`" || c == "$") out = out "\\" c
			else out = out c
		}
		print out
	}' </dev/null
}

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

if [ "$want_app" = 1 ]; then
	[ "$os" = darwin ] || die "--app is for macOS"
	[ -n "$here" ] && [ -x "$here/scripts/package-macos.sh" ] || die "--app needs a source checkout"
fi

if [ "$first" = 1 ] && [ "$uninstall" != 1 ] && [ "${MASAMONG_ALLOW_ROOT:-}" != 1 ]; then
	if [ "$(id -u 2>/dev/null || true)" = 0 ] && [ -n "${SUDO_USER:-}" ] && [ "${SUDO_USER:-}" != root ]; then
		die "Run this without sudo. Masamong goes into your own user folder and needs no administrator rights. (To install it for the root account on purpose: MASAMONG_ALLOW_ROOT=1)"
	fi
fi

# what the installed program knows of the service: running, no-console (it runs with its console turned off, so
# commands cannot reach it), starting, stopped, or unknown
service_state() {
	case "$("$bindir/masamong" status --output json 2>/dev/null </dev/null || true)" in
	*'"console":false'*) echo no-console ;;
	*'"running":true'*) echo running ;;
	*'"starting":true'*) echo starting ;;
	*'"starting":false'*) echo stopped ;;
	*) echo unknown ;; # an older version calls a service that is still starting "not running"
	esac
}

if [ "$uninstall" = 1 ]; then
	have_program=0
	if [ -e "$bindir/masamong" ] || [ -e "$bindir/masamongd" ]; then have_program=1; fi
	data_root=""
	if [ -x "$bindir/masamong" ]; then
		data_root=$("$bindir/masamong" status --output json 2>/dev/null </dev/null | sed -n 's/.*"data_root"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -1)
	fi
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT INT TERM
	if [ "$have_program" = 1 ]; then
		if [ -x "$bindir/masamong" ]; then
			"$bindir/masamong" autostart off --output json >/dev/null 2>&1 </dev/null || true
			"$bindir/masamong" stop --output json >/dev/null 2>&1 </dev/null || true
			case "$(service_state)" in
			running | starting | no-console)
				die "the service is still running, so nothing was removed. Stop it where it was started (masamong stop, its service manager such as systemctl, or Ctrl+C in its terminal), then run this again" ;;
			esac
		fi
		rm -f "$bindir/masamong" "$bindir/masamongd"
		rm -rf "$docdir"
		say "removed masamong from $bindir"
	else
		say "Nothing to remove in $bindir."
	fi
	rm -f "$HOME/.local/share/applications/masamong.desktop" "$HOME/.local/share/icons/hicolor/512x512/apps/masamong.png"
	if [ -e "$HOME/Applications/Masamong.app" ] && grep -qs "app.masamong.launcher" "$HOME/Applications/Masamong.app/Contents/Info.plist"; then
		rm -rf "$HOME/Applications/Masamong.app"
	fi
	for rc in "$HOME/.zshrc" "$HOME/.bash_profile" "$HOME/.bashrc" "$HOME/.profile"; do
		[ -f "$rc" ] || continue
		BINDIR="$bindir" awk '
			BEGIN { b = ENVIRON["BINDIR"]; s = "# added by masamong install.sh" }
			{
				if (index($0, b) > 0 && length($0) >= length(s) && substr($0, length($0) - length(s) + 1) == s) next
				print
			}
		' "$rc" >"$tmp/rc"
		if ! cmp -s "$tmp/rc" "$rc"; then
			cat "$tmp/rc" >"$rc"
		fi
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
trap 'rm -rf "$tmp"; if [ -n "${app_tmp:-}" ]; then rm -rf "$app_tmp"; fi' EXIT INT TERM

# Find a file next to the script or inside the release archive unpacked under $tmp.
locate() {
	if [ -n "$here" ] && [ -f "$here/$1" ]; then
		printf '%s\n' "$here/$1"
		return 0
	fi
	find "$tmp" -type f -name "$(basename -- "$1")" 2>/dev/null | head -1
}

rc_has_path_line() {
	[ -f "$1" ] || return 1
	BINDIR="$bindir" awk '
		BEGIN { b = ENVIRON["BINDIR"]; s = "# added by masamong install.sh" }
		{
			if (index($0, b) > 0 && length($0) >= length(s) && substr($0, length($0) - length(s) + 1) == s) { found = 1; exit }
		}
		END { exit !found }
	' "$1" </dev/null
}

# 1) a release archive ships the binaries next to this script
if [ -n "$here" ] && [ -x "$here/masamong" ] && [ -x "$here/masamongd" ] && [ ! -f "$here/go.mod" ]; then
	say "installing the prebuilt binaries from $here"
	cp "$here/masamong" "$here/masamongd" "$tmp/"
# 2) a source checkout builds with Go
elif [ -n "$here" ] && [ -f "$here/go.mod" ] && have go; then
	need=$(sed -n 's/^go \([0-9][0-9.]*\).*/\1/p' "$here/go.mod")
	have_go=$(go env GOVERSION </dev/null | sed 's/^go//')
	if [ "$(printf '%s\n%s\n' "$need" "$have_go" | sort -t. -k1,1n -k2,2n -k3,3n | head -1)" != "$need" ]; then
		die "Go $need or newer is needed (found $have_go). Update Go (https://go.dev/dl/) or use a release archive."
	fi
	version=$(git -C "$here" describe --tags --always --dirty 2>/dev/null </dev/null || echo dev)
	ldflags="-s -w -X masamong/internal/application.Version=$version"
	cgo=0
	# the macOS menu bar icon needs cgo (Xcode command line tools); without them the build has no icon
	if [ "$os" = darwin ] && xcrun --find clang >/dev/null 2>&1 </dev/null; then cgo=1; fi
	if [ "$os" = darwin ] && [ "$cgo" = 0 ]; then
		say "note: no Xcode command line tools (xcode-select --install); building without the menu bar icon"
	fi
	say "building masamong $version with $(go env GOVERSION </dev/null)…"
	(cd "$here" && CGO_ENABLED=$cgo go build -trimpath -ldflags "$ldflags" -o "$tmp/masamong" ./cmd/masamong </dev/null) || die "go build failed (see above)"
	(cd "$here" && CGO_ENABLED=$cgo go build -trimpath -ldflags "$ldflags" -o "$tmp/masamongd" ./cmd/masamongd </dev/null) || die "go build failed (see above)"
# 3) otherwise download the release for this computer
else
	tag="${MASAMONG_VERSION:-latest}"
	name="masamong_${os}_${arch}.tar.gz"
	if [ "$tag" = latest ]; then
		base="https://github.com/$REPO/releases/latest/download"
	else
		base="https://github.com/$REPO/releases/download/$tag"
	fi
	if ! have curl && ! have wget && ! have fetch; then
		die "This needs curl or wget. On Debian, Ubuntu and Raspberry Pi OS: sudo apt install curl"
	fi
	say "Downloading Masamong for $os/$arch…"
	fetch "$base/$name" "$tmp/$name" || die "The download did not work. Check the internet connection and run the same line again. If it keeps failing, see https://github.com/$REPO/releases"
	# the same check install.ps1 makes: the archive must match the release's SHA256SUMS
	fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || die "The download did not work. Check the internet connection and run the same line again. If it keeps failing, see https://github.com/$REPO/releases"
	want=$(awk -v n="$name" '$2 == n || $2 == "*" n { print tolower($1); exit }' "$tmp/SHA256SUMS" </dev/null)
	[ -n "$want" ] || die "SHA256SUMS has no checksum for $name"
	if have sha256sum; then
		got=$(sha256sum "$tmp/$name" </dev/null | awk '{ print tolower($1) }')
	elif have shasum; then
		got=$(shasum -a 256 "$tmp/$name" </dev/null | awk '{ print tolower($1) }')
	elif have sha256; then
		got=$(sha256 -q "$tmp/$name" </dev/null | tr '[:upper:]' '[:lower:]')
	else
		die "no SHA-256 tool (sha256sum, shasum or sha256) to check the download"
	fi
	[ "$got" = "$want" ] || die "checksum mismatch for $name: the download is damaged or not the published file"
	say "The download is complete and unchanged."
	tar -xzf "$tmp/$name" -C "$tmp" </dev/null || die "the archive is damaged"
	for b in masamong masamongd; do
		found=$(find "$tmp" -type f -name "$b" | head -1)
		[ -n "$found" ] || die "the archive has no $b"
		[ "$found" = "$tmp/$b" ] || mv "$found" "$tmp/$b"
	done
fi

if [ "$os" = darwin ]; then
	# downloaded files carry a quarantine flag that makes macOS refuse to run them
	xattr -d com.apple.quarantine "$tmp/masamong" "$tmp/masamongd" 2>/dev/null </dev/null || true
fi

# asked with a data folder that does not exist: an older release opens the default one for this question,
# and a program that is not installed yet must not migrate the live database
if ! MASAMONG_DATA_ROOT="$tmp/no-data" "$tmp/masamong" version --output json >/dev/null 2>"$tmp/version.err" </dev/null; then
	first_err=$(sed -n '1p' "$tmp/version.err" 2>/dev/null || true)
	if [ -n "$first_err" ]; then
		problem="the new masamong does not run on this computer
$first_err"
	else
		problem="the new masamong does not run on this computer"
	fi
	case "$first_err" in
	*"Permission denied"*)
		problem="$problem
The new masamong cannot run from $tmp. Run it again as: TMPDIR=\$HOME … Programs may not run from the folder for temporary files here. Run the same line again after: export TMPDIR=\"\$HOME\"" ;;
	esac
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
	xattr -d com.apple.quarantine "$bindir/masamong" "$bindir/masamongd" 2>/dev/null </dev/null || true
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
running)
	"$bindir/masamong" restart --output json >/dev/null 2>&1 </dev/null && say "restarted the running service with the new version" ||
		say "the service is still running the old version: run 'masamong restart'" ;;
starting) say "the service is still starting with the old version: run 'masamong restart' once it is up" ;;
no-console) say "the service is still running the old version, and its console is turned off: restart it where it was started (its service manager, for example systemctl, or Ctrl+C in its terminal)" ;;
esac

# desktop entries: a Linux desktop gets a launcher, macOS can get Masamong.app
if [ "$os" = linux ] && [ "$desktop" = 1 ]; then
	desktop_src=$(locate packaging/linux/masamong.desktop)
	if [ -n "$desktop_src" ]; then
		exec_esc=$(desktop_exec_escape "$bindir/masamong")
		mkdir -p "$HOME/.local/share/applications" "$HOME/.local/share/icons/hicolor/512x512/apps"
		EXEC_LINE="Exec=\"$exec_esc\" open" awk 'BEGIN { line = ENVIRON["EXEC_LINE"] } /^Exec=/ { print line; next } { print }' "$desktop_src" </dev/null >"$HOME/.local/share/applications/masamong.desktop"
		icon_src=$(locate assets/brand/app/app-icon-linux-512.png)
		if [ -n "$icon_src" ] && [ -f "$icon_src" ]; then
			cp "$icon_src" "$HOME/.local/share/icons/hicolor/512x512/apps/masamong.png"
		fi
		say "Masamong is in your applications menu."
	fi
fi
if [ "$want_app" = 1 ]; then
	mkdir -p "$HOME/Applications"
	"$here/scripts/package-macos.sh" "$HOME/Applications" >/dev/null && say "built $HOME/Applications/Masamong.app"
fi
if [ "$os" = darwin ] && [ "$no_app" != 1 ] && [ "$want_app" != 1 ]; then
	apps_dir="$HOME/Applications"
	app="$apps_dir/Masamong.app"
	if [ -e "$app" ] && ! grep -qs "app.masamong.launcher" "$app/Contents/Info.plist"; then
		say "$app was not made by Masamong, so it was left untouched."
	else
		mkdir -p "$apps_dir"
		app_tmp=$(mktemp -d "$apps_dir/.Masamong.app.XXXXXX") || die "cannot write $app"
		mkdir -p "$app_tmp/Contents/MacOS"
		icon_src=$(locate assets/brand/app/app-icon.icns)
		if [ -n "$icon_src" ] && [ -f "$icon_src" ]; then
			mkdir -p "$app_tmp/Contents/Resources"
			cp "$icon_src" "$app_tmp/Contents/Resources/app-icon.icns" || die "cannot write $app"
		fi
		app_version="${MASAMONG_VERSION:-1.0.0}"
		app_version=${app_version#v}
		case "$app_version" in "" | latest) app_version=1.0.0 ;; esac
		app_version=$(xml_escape "$app_version")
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
  <key>CFBundleShortVersionString</key><string>$app_version</string>
  <key>LSMinimumSystemVersion</key><string>13.0</string>
  <key>LSUIElement</key><true/>
</dict>
</plist>
PLIST
		bindir_sq=$(shell_quote "$bindir")
		apple_message="Masamong could not open its console. In Terminal, run: $bindir/masamong doctor"
		msg_esc=$(applescript_escape "$apple_message")
		dialog_sq=$(shell_quote "display dialog \"$msg_esc\" buttons {\"OK\"} default button \"OK\" with icon caution")
		launch="$app_tmp/Contents/MacOS/launch"
		{
			printf '%s\n' '#!/bin/sh'
			printf 'bindir=%s\n' "$bindir_sq"
			printf '%s\n' 'if [ ! -x "$bindir/masamong" ] || ! "$bindir/masamong" open --output json >/dev/null 2>&1; then'
			printf '  osascript -e %s >/dev/null 2>&1 || true\n' "$dialog_sq"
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
	*/zsh) rc="$HOME/.zshrc" ;;
	*/bash) if [ "$os" = darwin ]; then rc="$HOME/.bash_profile"; else rc="$HOME/.bashrc"; fi ;;
	*/fish) rc="" ; line="fish_add_path $bindir" ;;
	*) rc="$HOME/.profile" ;;
	esac
	if [ "$modify_path" = 1 ] && [ -n "$rc" ]; then
		if rc_has_path_line "$rc"; then
			say "$bindir is on your PATH in new terminal windows."
		else
			printf '\n%s  # added by masamong install.sh\n' "$line" >>"$rc"
			say "added $bindir to PATH in $rc — open a new terminal (or run: $line)"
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
		if "$bindir/masamong" open </dev/null; then
			exit 0
		fi
		say "The setup page did not open. Run: $cmd open"
		exit 0
	fi
else
	user=$(id -un 2>/dev/null || printf '%s' "${USER:-}")
	addr=""
	if [ -n "${SSH_CONNECTION:-}" ]; then
		addr=$(printf '%s\n' "$SSH_CONNECTION" | awk '{ print $3 }')
	fi
	if [ -z "$addr" ]; then addr=$(hostname 2>/dev/null </dev/null || uname -n 2>/dev/null || true); fi
	say "  1. Start it:                              $cmd start"
	if command -v systemctl >/dev/null 2>&1; then
		say "  2. Start it again after a restart:        $cmd autostart on"
		if command -v loginctl >/dev/null 2>&1; then
			say "  3. Keep it running after you log out:     loginctl enable-linger $user"
			next_no=4
		else
			next_no=3
		fi
	else
		say "  2. Start it again after a restart: run crontab -e and add the line  @reboot $bindir/masamong start"
		next_no=3
	fi
	say "  $next_no. On your own computer, with Masamong installed there too:"
	say "                                            masamong connect $user@$addr"
fi
}

main "$@"
