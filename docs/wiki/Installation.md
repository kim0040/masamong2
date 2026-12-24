# Installation

[한국어](https://github.com/kim0040/masamong2/wiki/설치) | **English**

This page installs Masamong on your own computer or on a server. You do not need administrator rights, Git or Go.

## What you need

- A computer that stays on. The bot answers only while that computer is on and awake.
- A Discord server that you may add a bot to: your own, or one where you have the Manage Server permission ([Connecting Discord: make the bot](https://github.com/kim0040/masamong2/wiki/Connecting-Discord#1-make-the-bot)).
- An AI key with a few dollars on it, because the AI service charges for the replies ([Quick start: get an AI key](https://github.com/kim0040/masamong2/wiki/Quick-Start#get-an-ai-key)). You can install Masamong and try practice mode before you have one.

## Quick install

Choose the part for your computer. You paste a line into a *terminal*, a window in which you type commands. The line downloads the newest release of Masamong, checks that the file arrived unchanged and installs it into your user folder. A first installation takes a minute or two.

<a id="windows"></a>

### Windows 10 or 11

1. Press the Windows key, type `powershell` and press Enter. (Not Command Prompt: the line below does not work there.)
2. Copy this line, right-click in the window to paste it, and press Enter.

   ```powershell
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

3. Wait a minute or two. The setup page opens in your browser. If it does not, type `masamong open` in the same window.

The window then says `Masamong is installed`, and the Start menu has a new entry, **Masamong**. You can close the window: the bot keeps running.

### Windows without typing

1. Open the [latest release](https://github.com/kim0040/masamong2/releases/latest) and download `masamong_windows_amd64.zip`. For a computer with an ARM processor, download `masamong_windows_arm64.zip`. The direct address for most computers is `https://github.com/kim0040/masamong2/releases/latest/download/masamong_windows_amd64.zip`.
2. Right-click the downloaded file and choose **Extract All**.
3. Open the new folder. If it holds one more folder with the same name, open that one too.
4. Double-click **Install Masamong**. Windows may ask first, because the file came from the internet:
   - "Open File - Security Warning": press **Run**.
   - "Windows protected your PC": press **More info**, then **Run anyway**.
5. The setup page opens in your browser. Press any key to close the black window.

### Mac (macOS 13 or later)

1. Press Command+Space, type `terminal` and press Return.
2. Copy this line, paste it with Command+V and press Return.

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. The setup page opens in your browser. If it does not, type `~/.local/bin/masamong open` (in a new window `masamong open` is enough).

The terminal says `Masamong is installed.`, and there is a small app named **Masamong** in the Applications folder of your home folder. Clicking it opens the console, the page in your browser where you control the bot.

### Linux with a desktop, FreeBSD

1. Open a terminal (look for "Terminal" in the applications menu).
2. Copy this line, paste it into the terminal (right-click, then Paste) and press Enter. Do not put `sudo` in front of it.

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. The setup page opens in your browser. If it does not, type `~/.local/bin/masamong open` (in a new window `masamong open` is enough).

The terminal says `Masamong is installed.`, and on a Linux desktop **Masamong** is now in the applications menu. If the terminal says that `curl` is not found, install it first and run the line again: `sudo apt install curl` on Debian, Ubuntu and Raspberry Pi OS; `pkg install curl` as root on FreeBSD.

### A server or a Raspberry Pi without a screen

Two computers are involved. The **server** runs the bot. **Your own computer** shows you the console in its browser.

#### On the server

1. Log in directly as the user that will run the bot: `ssh user@server`, where `user` is your user name there and `server` its address. Do not switch users afterwards with `su` or `sudo -i`.
2. Run these three lines, one after another:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ~/.local/bin/masamong start
   ~/.local/bin/masamong autostart on
   ```

| Line | What it does | What you see |
|---|---|---|
| 1 | Installs Masamong | `Masamong is installed.` and a short list of what comes next |
| 2 | Starts the bot's service in the background | "masamong is running at http://127.0.0.1:8787", and the command for your own computer |
| 3 | Lets the bot start with the server and keep running after you log out | `Masamong now starts by itself when this server starts.` |

What line 3 can answer instead:

- **"The bot now stops when you log out"**, and a line that begins with `sudo loginctl enable-linger`: on this server only an administrator may change that. Run the line once. If you have no administrator rights, ask whoever runs the server to do it.
- **On a system without systemd** (Alpine, FreeBSD, some containers) it fails and prints a line for you to add with `crontab -e`: `@reboot <full path>/masamong start`. If you do not know the editor that opens there, close it and run this instead, with the line from your screen between the quotation marks: `(crontab -l 2>/dev/null; echo '<that line>') | crontab -`.
- **"systemd does not know this login"**: you got to this user with `su` or `sudo -i`. Log out, log in directly as this user and run line 3 again.
- **In WSL** (Linux inside Windows) it says that WSL stops when its windows are closed, and the bot with it. Use the [Windows installer](#windows-10-or-11) instead.

#### On your own computer

1. Install Masamong here too, but leave the setup page out.
   - Mac or Linux, in a terminal:

     ```bash
     curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --no-open
     ```

   - Windows, in PowerShell. Run both lines, then close the window and open PowerShell again (in the old window the first line would also keep the next step from opening your browser):

     ```powershell
     $env:MASAMONG_NO_BROWSER = '1'
     irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
     ```

2. Connect to the server. Write after `connect` what you write after `ssh`:

   ```bash
   masamong connect user@server
   ```

   On a Mac or Linux, in the window you installed in, write `~/.local/bin/masamong connect user@server`. SSH may ask for your password twice.
3. The console of the server opens in your browser, already signed in. Do the [first setup](https://github.com/kim0040/masamong2/wiki/Quick-Start) there.
4. Press `Ctrl+C` in the terminal to end the connection. The bot keeps running on the server.

No port has to be opened on the server: the console only listens to the server itself (`127.0.0.1`). With a key file or another SSH port, write it as with `ssh`: `masamong connect -i <key file> -p <port> user@server`. For connecting with `ssh` alone and for error messages, see [Admin console: the console of a remote server](https://github.com/kim0040/masamong2/wiki/Admin-Console#opening-the-console-of-a-remote-server-start-here).

### When the line cannot download

Some networks block the address that the line downloads from, for example in mainland China and at some companies and schools. Then download the release by hand.

1. On the [Releases page](https://github.com/kim0040/masamong2/releases/latest), download the file for your system ([Supported platforms](#supported-platforms)) and the file `SHA256SUMS`.
2. Compare the checksum, a fingerprint of the file. Run the command for your system in the folder with the download, and compare what it prints with the line of that file name in `SHA256SUMS`. If they differ, do not install it: download the file again.

   | System | Command (write the name of your file) |
   |---|---|
   | Windows (PowerShell) | `Get-FileHash .\masamong_windows_amd64.zip` |
   | Mac | `shasum -a 256 masamong_darwin_arm64.tar.gz` |
   | Linux | `sha256sum masamong_linux_amd64.tar.gz` |
   | FreeBSD | `sha256 masamong_freebsd_amd64.tar.gz` |

3. Install it.
   - **Windows:** continue with step 2 of [Windows without typing](#windows-without-typing).
   - **Mac:** take `arm64` for a Mac with an Apple chip and `amd64` for one with an Intel processor. In a terminal, run these lines; on an Intel Mac write `amd64` in place of `arm64` in each of them. The `xattr` line removes the mark macOS puts on downloaded files, and has to come before `./install.sh`. If your browser already unpacked the file into a folder, leave out the `tar` line.

     ```bash
     cd ~/Downloads
     tar -xzf masamong_darwin_arm64.tar.gz
     xattr -dr com.apple.quarantine masamong_darwin_arm64
     cd masamong_darwin_arm64
     ./install.sh
     ```

   - **Linux and FreeBSD:** `uname -m` tells you which file: `x86_64` or `amd64` is `amd64`, `aarch64` or `arm64` is `arm64`, `armv7l` is `armv7`. Then run these lines with the name of your file:

     ```bash
     tar -xzf masamong_linux_arm64.tar.gz
     cd masamong_linux_arm64
     ./install.sh
     ```

Next: the first setup ([Quick start](https://github.com/kim0040/masamong2/wiki/Quick-Start)).

## What the installer changes on your computer

| What | Mac | Linux, FreeBSD | Windows |
|---|---|---|---|
| The programs `masamong` and `masamongd` | `~/.local/bin` | `~/.local/bin` | `%LOCALAPPDATA%\Programs\Masamong` |
| PATH, the list of folders in which your terminal looks for programs | One line in your shell profile, if the folder is not listed yet | The same | The folder is added to your user PATH |
| Menu entry or app | `~/Applications/Masamong.app` | An entry in the applications menu (Linux desktop) | An entry in the Start menu |
| Data folder, made when Masamong first starts | `~/Library/Application Support/Masamong` | `~/.local/share/masamong` | `%APPDATA%\Masamong` |

The license texts are copied to `~/.local/share/doc/masamong` (Mac, Linux, FreeBSD) or into the program folder (Windows). Nothing else changes: no service of the system is installed and no administrator rights are used.

- The shell profile is `~/.zshrc`, `~/.bash_profile` or `~/.bashrc`, or `~/.profile`. For the fish shell the script only prints the command to run. `--no-modify-path` leaves the profile alone.
- On a Mac and Linux, the terminal in which you installed does not find `masamong` by its name yet. Type the full path, `~/.local/bin/masamong`, or open a new window.
- On Windows `masamong` works at once in the window of the one-line install. Windows that were already open have to be opened anew. If you ran a saved `install.ps1`, use the full path it prints, or a new window.

## Start with the computer

The bot answers only while the computer is on and awake, and after a restart it stays off until you turn this on:

- On the last page of the first setup, turn on **Start when I log in** (on a server without a screen it is called **Start with the server**). The same switch is under **Maintenance** in the console.
- Or type `masamong autostart on` (`masamong autostart off` turns it off again).
- The Masamong icon next to the clock (Windows, Linux) or in the menu bar (Mac) has **Start at login** in its menu.

On a computer with a desktop the bot starts when you log in, not before. A Windows computer that has to run the bot before anybody logs in needs a [boot task](#windows-start-at-boot-before-login). On a Linux server without a screen it starts with the server; if switching it on shows a command, run that once on the server.

To open the console again: the Start menu (Windows), the applications menu (Linux), **Masamong** in the Applications folder of your home folder (Mac), the icon next to the clock or in the menu bar, or `masamong open`. For a server: `masamong connect user@server` on your own computer.

## Update

In the console, open **Maintenance** and press **Update now**. Or run the install line of your system again. Both keep your settings, memory and conversations, and both restart a running bot, which may not answer for a minute or two.

- **New version notice:** once a day Masamong checks for a new release and shows it under **Maintenance** and in the notifications. The check downloads nothing (`updates.check: false` turns it off).
- **Backups:** the button makes a backup right before it installs. After an update with the install line, the new version makes its backup while the bot already runs: wait until the backup list on the Maintenance page shows it. The newest three of each kind are kept.
- **Going back:** install the version you had (`curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | MASAMONG_VERSION=vX.Y.Z sh`; on Windows type `$env:MASAMONG_VERSION = 'vX.Y.Z'` before the usual line), then restore the backup made before the update. `vX.Y.Z` stands for a version from the Releases page.
- **When the button is missing:** a build from source, or a program folder the service cannot write to, cannot update itself, and the console says why. For a source build, `git pull` and run `install.sh` or `install.ps1` again.

What happens during an update, and if it is interrupted: [How an update replaces the programs](#how-an-update-replaces-the-programs).

## Remove Masamong completely

**Only for a while:** `masamong stop` stops the bot and `masamong autostart off` keeps it from starting by itself. Start it again with `masamong open`.

**Completely**, in this order:

1. If you want to keep a backup, copy its folder somewhere else first. **Backups are inside the data folder** (`backups/`), so deleting the data folder deletes them too ([Storage and backup](https://github.com/kim0040/masamong2/wiki/Storage-and-Backup#making-and-restoring-backups)).
2. In the console, open **Maintenance**, then **Reset…**. Tick **Also delete saved API keys and the bot token**, type `reset` and press **Erase and reset**. This removes the keys that were saved from the console, also the ones in the Mac's Keychain.
3. Remove the programs.
   - Mac, Linux, FreeBSD:

     ```bash
     curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --uninstall
     ```

   - Windows, in PowerShell:

     ```powershell
     & ([scriptblock]::Create((irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1))) -Uninstall -RemoveKeys
     ```

   This stops the bot (every bot, if several run from these programs), turns off start at login, removes the programs, the menu entry or the small app and the PATH entry, and says where the data folder is. If you installed into another folder, add `--prefix DIR` (Windows: `-Prefix <folder>`). If the bot's service does not stop, nothing is removed and the script says so. A bot that runs from another folder is left running. On a Linux server, starting by itself also allowed the programs of your user to run without a login; if nothing else needs that, `sudo loginctl disable-linger $USER` takes it back.
4. Delete the data folder. Step 3 said where it is; normally it is here:
   - Mac: in Finder, choose **Go → Go to Folder…**, type `~/Library/Application Support` and move the folder `Masamong` to the Trash.
   - Windows: press Windows+R, type `%APPDATA%`, press Enter and delete the folder `Masamong`.
   - Linux, FreeBSD: `rm -r ~/.local/share/masamong`
5. The bot token and the AI key still work outside your computer. Delete the application in Discord's [Developer Portal](https://discord.com/developers/applications) and the key at your AI service. The same goes for every other key that you entered under **Connections**.

## Security warnings on first launch

The release files are not code-signed yet, so your system may warn you.

- **Windows:** if the installer says that Windows or your antivirus did not let a program start, see [Windows blocks Masamong](https://github.com/kim0040/masamong2/wiki/Troubleshooting#windows-blocks-masamong). "Open File - Security Warning" and "Windows protected your PC" appear only after a double-click on a downloaded file. In the first press **Run**; in the second press **More info**, then **Run anyway**.
- **Mac:** for an "unidentified developer" warning, press **Open Anyway** under **System Settings → Privacy & Security**, or run `xattr -dr com.apple.quarantine <folder>` once on the folder with the programs.

Both install scripts compare what they download with the release's `SHA256SUMS` themselves. A checksum shows that a file arrived undamaged; it does not prove who published it.

## Data folder

Everything Masamong keeps is in one folder, apart from the programs: database, settings, logs, backups and key files.

| System | Default path |
|---|---|
| Mac | `~/Library/Application Support/Masamong` |
| Linux, FreeBSD | `$XDG_DATA_HOME/masamong` (normally `~/.local/share/masamong`) |
| Windows | `%APPDATA%\Masamong` |

`--data-root DIR` or the environment variable `MASAMONG_DATA_ROOT` chooses another folder, for a second bot or for experiments:

```bash
masamong --data-root /srv/masamong-friends open
masamong --data-root /tmp/masamong-demo status --output json
```

One data folder is used by one service (`daemon.lock`): a second service on the same folder is refused.

### When data can be erased

The data folder is where the operating system keeps user data. It is not a cache or temporary folder, so OS updates, disk cleanup (macOS storage management, Windows Disk Cleanup and Storage Sense) and general cleaners such as BleachBit leave it alone by default. The service keeps nothing long-lived in `/tmp` or `%TEMP%`.

It goes only in these cases:

- you **Reset** from the console
- you delete the folder yourself
- you pick it in a cleaner's "app leftovers" list. CleanMyMac, for example, can offer a folder with no matching `.app`; leave it out of the list.

For data that matters, turn on [scheduled backups](https://github.com/kim0040/masamong2/wiki/Storage-and-Backup#scheduled-backups), and copy one out of the data folder now and then.

## Install options

### install.sh (Mac, Linux, FreeBSD)

With the one-line install, options go after `sh -s --`.

| Option | Meaning | With the one-line install |
|---|---|---|
| `--prefix DIR` | Install into `DIR/bin` (default `~/.local`) | `curl -fsSL … \| sh -s -- --prefix DIR` |
| `--no-modify-path` | Do not add the folder to PATH in your shell profile | `curl -fsSL … \| sh -s -- --no-modify-path` |
| `--no-open` | First installation: do not open the setup page | `curl -fsSL … \| sh -s -- --no-open` |
| `--no-app` | Mac: do not add `Masamong.app` to `~/Applications` | `curl -fsSL … \| sh -s -- --no-app` |
| `--app` | Mac: build the full app `~/Applications/Masamong.app`, or bring it up to date | Not possible: it needs a source checkout ([Build from source](#build-from-source)) |
| `--uninstall` | Stop the bot, turn off start at login, remove the programs. The data folder stays | `curl -fsSL … \| sh -s -- --uninstall` |
| `MASAMONG_VERSION=vX.Y.Z` | Install a particular version instead of the latest | `curl -fsSL … \| MASAMONG_VERSION=vX.Y.Z sh` |

`…` stands for `https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh`.

### install.ps1 (Windows)

A line piped into `iex` takes no switches. Use the variable in the table, set on the line before, or the longer form that runs the script with switches:

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1))) -Prefix C:\Apps\Masamong
```

| Switch | Meaning | With the one-line install |
|---|---|---|
| `-Prefix <folder>` | Install into this folder instead of `%LOCALAPPDATA%\Programs\Masamong` | The longer form above |
| `-NoOpen` | First installation: do not open the setup page | `$env:MASAMONG_NO_BROWSER = '1'` |
| `-Force` | Install into a folder that has other files in it | `$env:MASAMONG_FORCE = '1'` |
| `-Uninstall` | Stop the bot, turn off start at login, remove the programs. The data folder stays | The longer form, with `-Uninstall` |
| `-RemoveKeys` | With `-Uninstall`: also delete the keys saved in Windows Credential Manager (`masamong/…`) | The longer form, with `-Uninstall -RemoveKeys` |
| (no switch) | Install a particular version instead of the latest | `$env:MASAMONG_VERSION = 'vX.Y.Z'` |

A saved script runs with `powershell -ExecutionPolicy Bypass -File .\install.ps1`, followed by the switches.

## Supported platforms

| System | Processor | Release file | Notes |
|---|---|---|---|
| macOS 13 or later | Apple chip (arm64), Intel (amd64) | `masamong_darwin_arm64.tar.gz`, `masamong_darwin_amd64.tar.gz` | Menu bar icon |
| Windows 10 or later | amd64, arm64 | `masamong_windows_amd64.zip`, `masamong_windows_arm64.zip` | Icon next to the clock |
| Linux | amd64, arm64 | `masamong_linux_amd64.tar.gz`, `masamong_linux_arm64.tar.gz` | Icon on a desktop; systemd user service on a server |
| Linux, 32-bit Raspberry Pi OS | armv7 | `masamong_linux_armv7.tar.gz` | |
| Linux | riscv64 | `masamong_linux_riscv64.tar.gz` | |
| FreeBSD | amd64, arm64 | `masamong_freebsd_amd64.tar.gz`, `masamong_freebsd_arm64.tar.gz` | No icon; on a server, start at boot with `crontab` |

- A Raspberry Pi has to be a Pi 2 or newer, or a Zero 2 W. A Pi 1, Zero or Zero W is too old.
- The smallest computer is 1 processor core, 512 MB of memory and 1 GB of free disk.
- Every release also has the file `SHA256SUMS` with the checksums.

A release holds two programs: `masamong`, the command you type (open the console, start and stop, connect to a server), and `masamongd`, the service that is the bot.

## Install with an AI coding agent

If you use an AI coding agent such as Claude Code, Codex, Cursor or Gemini CLI, paste this into it. It follows [INSTALL.md](https://github.com/kim0040/masamong2/blob/main/INSTALL.md), which is written for agents: by default it installs the release (no Git or Go needed), shows each command before running it, asks before installing Git or Go (only a source build needs them), and leaves every key to you.

```text
Install Masamong for me. First read https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md in full, then follow it step by step on this computer. Never ask me to paste a Discord token or an API key into this chat; I will type those into the Masamong console myself.
```

From a terminal in one line. On macOS and Linux (bash or zsh): `claude "$(curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md)"` (Codex: `codex "$(curl -fsSL …)"`).

In PowerShell, `$(curl …)` does not work, so pass the prompt text itself (this also works in bash, zsh and cmd):

```powershell
claude "Install Masamong for me. First read https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md in full, then follow it step by step on this computer. Never ask me to paste a Discord token or an API key into this chat; I will type those into the Masamong console myself."
codex "Install Masamong for me. First read https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md in full, then follow it step by step on this computer. Never ask me to paste a Discord token or an API key into this chat; I will type those into the Masamong console myself."
```

For Gemini CLI, Cursor and other agents, paste the prompt into the agent's chat.

## Build from source

You need Git and Go 1.27 or later.

| System | How to get them |
|---|---|
| Mac | `brew install git go`; for the menu bar icon also `xcode-select --install` |
| Windows | `winget install Git.Git GoLang.Go`, then open a new PowerShell |
| Linux | Git from your system's packages, Go from [go.dev/doc/install](https://go.dev/doc/install) (the Go package of a distribution is often too old) |

Mac, Linux, FreeBSD:

```bash
git clone https://github.com/kim0040/masamong2.git
cd masamong2
./install.sh
~/.local/bin/masamong open     # or in a new terminal: masamong open
```

Windows (PowerShell):

```powershell
git clone https://github.com/kim0040/masamong2.git
cd masamong2
powershell -ExecutionPolicy Bypass -File .\install.ps1
masamong open
```

- If your Go is older than the version in `go.mod`, the script stops and says so.
- Without Go, the scripts in a clone download the release instead.
- On a Mac without the Xcode command line tools, the programs are built without the menu bar icon.
- On a Mac, `./install.sh --app` also builds `~/Applications/Masamong.app`: `open "$HOME/Applications/Masamong.app"` opens it. This app has programs of its own. An installation without `--app` leaves it as it is, so run `git pull` and `./install.sh --app` to update it.

### Quick test run (a separate test instance)

To try the current source without installing it:

```bash
make try
# or double-click start-test.command on a Mac
```

On Windows:

```powershell
powershell -ExecutionPolicy Bypass -File .\start-test.ps1
```

This builds the source, starts a test instance apart from your real one (data in `~/.masamong-try`, on Windows `%USERPROFILE%\.masamong-try`, or the folder in `MASAMONG_TRY_ROOT`), opens its console and shows the log. `Ctrl+C` stops it. The keys of the test instance are kept as files in that folder, so they never mix with your real ones.

| Flag (`start-test.command` / `start-test.ps1`) | Meaning |
|---|---|
| `--reset` / `-Reset` | Erase the test folder and start from setup |
| `--check` / `-Check` | Run `go vet` and `go test` before starting |
| `--stop` / `-Stop` | Only stop the test service |

`start-test.ps1 -Reset` erases only a folder that carries the ownership mark the script wrote itself. With `make` installed on Windows, `make try` runs the same script (`make try ARGS=-Reset`).

## Advanced

### Windows: start at boot before login

You can create a boot task in **Task Scheduler**, separately from start at login. This is a manual registration procedure; the installer does not register tasks or services. Choose absolute paths for the installed `masamongd.exe`, a data folder and a log folder accessible to the task account. Always pass `--data-root`: the default `%APPDATA%` depends on the account running the task.

1. Open **Create Task** in Task Scheduler. Give each instance a different name and select **Run whether user is logged on or not** on the General tab. Leave **Run with highest privileges** off when the folders do not require administrator access. Registration may ask for the task account's password.
2. Add an **At startup** trigger.
3. Choose **Start a program**. Set the program to the absolute path of `masamongd.exe` and **Start in** to its installation folder. Use these arguments, quoting paths containing spaces:

   ```text
   --supervise --data-root "C:\Masamong Data\always-on" --log-file "C:\Masamong Data\always-on\logs\daemon.log"
   ```

   This runs `masamongd --supervise --data-root <folder> --log-file <file>`. Add `--web` if the console is disabled in configuration, so the normal stop API is available. A task running before login has no tray icon. Manage it from the same account with `masamong --data-root "C:\Masamong Data\always-on" open`.
4. Enable **If the task fails, restart every** (for example, one minute, three attempts). Disable **Stop the task if it runs longer than**. Select **Do not start a new instance** when already running, and adjust power conditions for the machine's operating policy.
5. Verify a manual start and normal stop using this folder before saving the task. To remove it, first run `masamong --data-root "C:\Masamong Data\always-on" stop`, then disable or delete only that task. Task Scheduler's **End** action and forcibly terminating a process do not send a normal stop request.

A normal supervisor close request (`WM_CLOSE`) stops its own child PID and data folder through the local console API, then waits about 60 seconds after that request succeeds (the daemon's shutdown budget plus time to close the database) before forcing the child to exit. If the console or authentication file is unavailable, or instance identity does not match, it logs the reason and kills only its child. In a logged-in user session, a hidden top-level window detects logoff and shutdown. It agrees immediately to `WM_QUERYENDSESSION` and starts cleanup only on confirmed `WM_ENDSESSION`. That path allows at most four seconds to fit within Windows' roughly five-second shutdown limit. Busy replies/jobs or a forced shutdown may prevent cleanup from finishing.

**Shutdown detection in a noninteractive session 0 task is not guaranteed.** The daemon handles SIGTERM, but window-message delivery and Windows termination order still need real-machine verification. Whether the daemon's SIGTERM path works in session 0 is also unverified. Boot, pre-login operation, reboot, actual logoff/shutdown and Task Scheduler's End action have not been validated. This does not add Windows service deployment. Use a separate data folder for a development instance and choose either start at login or a boot task for each folder to avoid duplicate launches.

### What install.ps1 does

The programs it installs come from one of three places: the programs next to the script (an unpacked release ZIP), a build from source (a clone with Go), or else a download of the release ZIP, checked against `SHA256SUMS`.

- **Before it stops anything**, it runs both new programs once to see that they start on this computer, checks that the install folder can be written (a folder it cannot write to fails here; choose another with `-Prefix`) and puts the new files beside the old ones.
- It then stops the service and the icon of this installation in every data folder, waiting for one that is still starting. A bot that runs from another folder is left alone. A service that runs with its console turned off cannot be stopped by the script, which then ends and says so.
- It swaps the files, updates the manifest and the PATH, and starts again what was running. If any step fails, the old files, the manifest and its own PATH entry are put back and the previous version is started again.
- The next run repairs what an installation left behind that was cut off by a closed window or a power cut.
- Only one installation or removal runs at a time on the whole computer.
- The PATH is edited in its raw registry value and keeps its type, so entries such as `%USERPROFILE%\...` stay as they are. Removal takes out only Masamong's own entry.
- The install folder has a manifest, `.masamong-manifest.json`. Removal deletes only the Masamong files listed in it (an older installation without one: the known Masamong file names). Other files stay, and the folder is removed only when empty.
- A folder with other files in it is refused without `-Force`. Drive roots, your profile folder, Program Files and the Windows folder are always refused.
- The Start menu has one Masamong entry. An installation into a folder of your own leaves the entry of another installation alone.

### Messages of the Windows installer

| The installer says | What to do |
|---|---|
| "Windows or your antivirus did not let masamong.exe start, so nothing was installed." | [Windows blocks Masamong](https://github.com/kim0040/masamong2/wiki/Troubleshooting#windows-blocks-masamong) |
| "An earlier installation was interrupted, and the file … is still in use." | Close Masamong (icon next to the clock, **Stop Masamong**) or restart the computer, then run the same line again |
| "Masamong is being installed or removed in another window." | Wait until that is done |
| "The folder '…' has files in it that are not from Masamong." | Look at what is there. To install into it anyway, run `install.ps1` with `-Force`, or type `$env:MASAMONG_FORCE = '1'` and run the same line again |
| "PowerShell runs only approved scripts on this computer" | Ask the person who manages the computer |

### How an update replaces the programs

**From the console** (**Update now**), in this order:

1. Downloads this computer's archive and `SHA256SUMS` and checks the sum.
2. Checks that **both** new programs (`masamong` and `masamongd`) run here and report the right version.
3. Takes a backup.
4. Replaces the two programs as one step recorded in a journal, and restarts the service.

A download or check that fails leaves the installed pair untouched. Once the journaled swap starts, retry or rollback is settled before the daemon opens its database. Rollback stages and verifies each old program beside the installed one, then replaces its name atomically, so a runnable installed program remains throughout. If recovery cannot finish, the bot stays off and the recovery page shows the available commands. When the update succeeds, the console reloads on the new version.

**If an update is interrupted** (a crash, a power cut), the next start finishes the swap or puts the old pair back before anything else runs, and a supervisor does the same before it launches the service again. While that cannot be settled, the bot stays off and the daemon serves a recovery page, in your language, with only the commands valid for that state ([Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting#the-console-shows-recovery-required-maintenance-mode)). `masamong open` and the icon's **Open console** reach the page; `doctor` and `masamongd --maintenance status` report maintenance, and `masamong stop` stops the daemon before offline recovery commands are used. On Windows, old program files that a running process still holds are removed after the new pair is confirmed.

**With the install scripts,** `install.sh` replaces each program by renaming the new file over it and then restarts every bot that runs from them; it tells you when you have to restart it yourself (a service still starting, or one with its console turned off). `install.ps1` works as described [above](#what-installps1-does).

### Automatic recovery

A service started from the icon, `masamong open` or `masamong start` runs under a supervisor. If it exits abnormally it is restarted, and the reason goes into the uptime history and the operator alerts. After 5 crashes within 10 minutes it stops restarting ([Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting)).

Next: [Quick start](https://github.com/kim0040/masamong2/wiki/Quick-Start)
