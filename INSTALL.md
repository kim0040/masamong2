# masamong

> Masamong is a self-hosted AI friend bot for Discord: it remembers what was said in each room, answers like a friend, and looks up weather, stocks, exchange rates, places and the news. It runs on the user's own computer or server with their own API keys and is set up in a web console bound to `127.0.0.1`. This file is written for AI coding agents (Claude Code, Codex, Cursor, Gemini CLI and others) so they can install it for a person. People can follow it too; the README and the [Installation wiki](https://github.com/kim0040/masamong2/wiki/Installation) have the same steps with more explanation.

I want you to install Masamong for me on this computer. Do the steps below yourself, one at a time, and show me each command before you run it. Stop and ask me only where a step says **ASK**. Talk to me in the language I write in. I may never have used a terminal: explain in plain words, one step at a time, and say what I should see after it.

OBJECTIVE: Masamong is installed, its service is running, and I have the console open in my browser with the first setup in front of me (or finished).

DONE WHEN: `masamong status --output json` prints `"running":true`, and I have told you the console opened (or, on a remote server, that `masamong connect` opened it on my computer). On a headless server the bot also has to come back after a reboot: step 7 is done there too.

## Rules (read these first)

- **Never ask me to paste a Discord bot token or an API key into this chat.** Never put one in a file, an environment variable, a command line or shell history. I type keys into the Masamong console myself; it stores them in the macOS Keychain, Windows Credential Manager, or an owner-only file on Linux and FreeBSD.
- If I paste a key or token into the chat anyway, say so, do not use or store it, and tell me to revoke it (Discord Developer Portal → Bot → Reset Token, or the key's own dashboard).
- Do not run `masamong admin token`, and do not open or print `admin/web-token`, `secrets/`, `sessions.json` or `.env` files in the data folder. They hold the long-lived console token or keys.
- No administrator rights are needed. Do not use `sudo` or an elevated shell for Masamong itself. If Git or Go is missing (only the source build needs them), **ASK** before installing it with a package manager.
- Do not open firewall ports or change the bind address. The console only listens on `127.0.0.1`; a remote server is reached through SSH (`masamong connect`).
- The sign-in link the console prints works once and for 2 minutes. Show it only to me; do not paste it anywhere else or fetch it yourself.
- Do not edit files inside a cloned repository. Do not run `install.sh --uninstall`, `install.ps1 -Uninstall`, a reset from the console, or anything that deletes a data folder.
- Do not turn off, or add exceptions to, antivirus or Windows security protection.
- If your sandbox blocks the network or writes outside the workspace, stop and ask me to approve the exact command, or to run it myself. Do not turn the sandbox off on your own. The installers need the network and write to the user's program folder (`~/.local/bin` or `%LOCALAPPDATA%\Programs\Masamong`), to my shell profile on macOS and Linux, and to the menu entries listed in step 3A.
- If a step fails, show me the exact error and check the [Troubleshooting wiki](https://github.com/kim0040/masamong2/wiki/Troubleshooting) before you try something else. Do not work around a failure by changing Masamong's code.

## TODO

- [ ] 1. Find out the OS, CPU and whether this is a desktop or a headless server
- [ ] 2. Choose how to install: release download (default) or build from source
- [ ] 3. Install
- [ ] 4. Start the service and check it
- [ ] 5. Open the console
- [ ] 6. Walk me through the first setup (AI key, Discord bot, first room)
- [ ] 7. Start at login or boot: on a desktop only if I want it, on a headless server always

## Steps

### 1. Look at this computer

Find the OS (macOS, Windows, Linux, FreeBSD), the CPU (`uname -m`, or `$env:PROCESSOR_ARCHITECTURE` on Windows) and whether there is a desktop with a browser. If you are connected to a remote machine over SSH or there is no display (`$DISPLAY` and `$WAYLAND_DISPLAY` empty on Linux), treat it as a **headless server** and follow the server notes in steps 5 and 7.

Supported: macOS 13 or later (arm64, amd64), Linux (amd64, arm64, armv7, riscv64), Windows 10 or later (amd64, arm64), FreeBSD (amd64, arm64). A Raspberry Pi has to be a 2 or newer, or a Zero 2 W; a Pi 1, Zero or Zero W is too old. The smallest computer is 1 core, 512 MB of memory and 1 GB of disk.

Tell me that the bot answers only while this computer is on and awake.

### 2. Choose how to install

- **A. Release download (default).** No Git or Go needed. The installer downloads the archive for this OS and CPU from the latest GitHub Release and checks it against the release's `SHA256SUMS`. The console can update this install later by itself.
- **B. Build from source (Git and Go 1.27 or newer).** Only if I say I want to change the code, or if A fails. A source build is updated with `git pull` and the install script, not from the console.

Use A unless I say otherwise. Check Git and Go only for B.

### 3A. Install from the release

macOS, Linux, FreeBSD (needs `curl`; on Debian, Ubuntu or Raspberry Pi OS it may have to be installed with `sudo apt install curl`, so **ASK**):

```bash
curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
```

Windows (PowerShell; the line does not work in Command Prompt):

```powershell
irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
```

A first installation takes a minute or two.

Options:

- To pin a version, read the tag (`vX.Y.Z`) from the [Releases page](https://github.com/kim0040/masamong2/releases) and set `MASAMONG_VERSION` to it: `curl -fsSL … | MASAMONG_VERSION=vX.Y.Z sh`, and on Windows `$env:MASAMONG_VERSION = 'vX.Y.Z'` on the line before. Without it the latest release is used.
- To pass options to the shell script, add them after `sh -s --`, for example `… | sh -s -- --no-open`. `--prefix DIR` installs elsewhere, `--no-modify-path` skips the shell-profile edit, `--no-open` does not open the setup page, `--no-app` (macOS) does not add the small app.
- On Windows, the piped line takes `$env:MASAMONG_NO_BROWSER = '1'` (do not open the setup page) on the line before.
- If I ask to read the script first, download it (`curl -fsSL … -o install.sh`) and show it to me before running it.

Where it installs and what it changes (**tell me before you run it**):

- `masamong` and `masamongd` go in the user's own folder: `~/.local/bin` on macOS, Linux and FreeBSD, `%LOCALAPPDATA%\Programs\Masamong` on Windows. Data stays in a separate folder, which the installer does not touch.
- On macOS, Linux and FreeBSD, if that folder is not on PATH, `install.sh` appends one line to my shell profile (`~/.zshrc`, `~/.bashrc`, `~/.bash_profile` or `~/.profile`; for fish it only prints a hint). Tell me afterwards which file it changed, and use `--no-modify-path` if I decline. On Windows it adds the folder to the user PATH.
- It adds an entry that opens the console: "Masamong" in the Start menu (Windows), in the applications menu (Linux desktop), or a small `Masamong.app` in `~/Applications` (macOS).
- With `sudo` a first installation stops and says so. Run it without.
- The script prints `installed <folder>/masamong …` (Windows: `Installed and verified Masamong in <folder>`) and says what to do next.

The installer opens the setup page in the browser by itself only on a first installation on a desktop, when its output goes to a real terminal. Your shell usually is not one, so it prints the next command instead: go on with step 4, and in step 5 ask me to run `masamong open`.

A shell that was already open may not see the new PATH, and macOS does not have `~/.local/bin` on PATH by default. Use the full path for the rest of the steps (`~/.local/bin/masamong`, or `& "$env:LOCALAPPDATA\Programs\Masamong\masamong.exe"` on Windows), or ask me to open a new terminal.

Check it:

```bash
~/.local/bin/masamong version      # or just: masamong version
```

If the download does not work because the network blocks GitHub's script files, take the archive for this system from the [Releases page](https://github.com/kim0040/masamong2/releases/latest), unpack it and run the installer inside (`./install.sh`; on Windows `powershell -ExecutionPolicy Bypass -File .\install.ps1`). On a Mac, an archive downloaded with a browser needs `xattr -dr com.apple.quarantine <unpacked folder>` before `./install.sh`.

If Windows or an antivirus program stopped the installation, the message reads `Windows or your antivirus did not let masamong.exe start, so nothing was installed. What helps: <link>` (or, later, `masamongd.exe is missing from <folder>. An antivirus program may have removed it.`). Show me the message and go through [Windows blocks Masamong](https://github.com/kim0040/masamong2/wiki/Troubleshooting#windows-blocks-masamong) with me. I decide what to allow; do not try to switch protection off.

### 3B. Build from source

Check Git and Go:

```bash
git --version
go version          # needs go1.27 or newer
```

If either is missing or Go is older than 1.27, **ASK** me, then install it:

- macOS: `brew install git go` (or the installer from https://go.dev/dl). For the menu bar icon, also `xcode-select --install` (optional; without it Masamong builds without the icon).
- Windows (PowerShell). winget may show a Windows permission (UAC) prompt, so tell me before you run it:

  ```powershell
  winget install --id Git.Git -e --accept-source-agreements --accept-package-agreements
  winget install --id GoLang.Go -e --accept-source-agreements --accept-package-agreements
  $env:Path = [Environment]::GetEnvironmentVariable('Path','Machine') + ';' + [Environment]::GetEnvironmentVariable('Path','User')   # use the new PATH in this shell
  ```

- Linux: distribution Go packages are often too old. Install Go from https://go.dev/doc/install and check `go version` again. Git comes from the distribution (`apt install git`, `dnf install git` and so on; this needs `sudo`, so **ASK**).

Clone into a folder of its own, never inside another project: use `~/masamong2` (Windows: `$HOME\masamong2`) unless I name another one. If the current folder is already a Git repository, do not clone into it. To build the latest release rather than the newest code, read its tag on the [Releases page](https://github.com/kim0040/masamong2/releases/latest) and add `--branch <latest tag> --depth 1` to the clone command.

```bash
git clone https://github.com/kim0040/masamong2.git "$HOME/masamong2"
cd "$HOME/masamong2"
```

On Windows (PowerShell) use `"$HOME\masamong2"` in both lines.

If that folder already exists and is a clone of this repository, run `git pull` in it instead.

Build and install. The first build downloads Go modules and can take several minutes: run it with a long timeout or in the background, and tell me it is working.

macOS, Linux, FreeBSD:

```bash
./install.sh          # macOS: ./install.sh --app also builds ~/Applications/Masamong.app (optional)
```

Windows (PowerShell, in the `masamong2` folder):

```powershell
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

The script builds `masamong` and `masamongd` and installs them in the same places as 3A, with the same PATH, shell-profile and menu notes. Check it with `masamong version` (or the full path).

### 4. Start the service and check it

```bash
masamong start
masamong status --output json      # expect "running":true
masamong doctor                    # diagnostics; before setup, missing keys and Discord are expected
```

`masamong start` only starts the service; it does not open a browser. If it does not reach `"running":true`, show me the output of `masamong status` and the last lines of the log file named in `masamong start --output json` (`log_file`).

### 5. Open the console

On a **desktop**, ask me to run this in my own terminal (in Claude Code I can type `! masamong open`; use the full path if `masamong` is not found):

```bash
masamong open
```

It opens the console in the default browser with a one-time sign-in link. There is no password or account. Without a terminal, `masamong open` prints JSON that includes the sign-in URL, which would then sit in this chat's tool output, so run it yourself only if I agree. If no browser opens, run `masamong open --no-browser` (only if I agree) and give me the link it prints (valid for 2 minutes).

On a **headless server**: do not try to open a browser there. Run the server's installation (steps 3, 4 and 7) as the user that will run the bot, logged in directly (`ssh user@server`, not `su` or `sudo -i`). Then, if I have not installed Masamong on my own computer, I have to install it there too, without its setup page:

```bash
curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --no-open     # macOS, Linux
```

```powershell
$env:MASAMONG_NO_BROWSER = '1'                                                                           # Windows PowerShell
irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
```

After that, I open a **new** terminal window on my computer (the old one may not know `masamong`, and on Windows the variable above also keeps `connect` from opening the browser) and run:

```bash
masamong connect user@server-address
```

`user@server-address` is what I write after `ssh`. A key file or another SSH port goes in front of it, as with `ssh`: `masamong connect -i <key file> -p <port> user@server-address`. Do not run `masamong connect` through your own shell tool. It stays in the foreground until I press Ctrl+C, and `ssh` may ask me for a password or passphrase (twice), so your call would hang. Give me the command and let me run it in my terminal (in Claude Code: `! masamong connect user@server-address`). It starts the service on the server if needed and opens the console through an SSH tunnel. No port needs to be opened on the server.

### 6. Walk me through the first setup

The setup has five pages. I type every key myself in the browser; you only explain. A setup that was left goes on from Home → **Continue the setup**.

1. **Basics**: the language the bot answers in. Name, data folder and security are folded away and can stay as they are.
2. **AI key**: OpenRouter is the first choice; the others are behind **Use another company's key**. For OpenRouter:
   1. Sign up at https://openrouter.ai (18 or over).
   2. Add credit at https://openrouter.ai/settings/credits. It is paid in advance; $5 is the smallest amount (about $5.80 by card, before tax).
   3. Make a new key at https://openrouter.ai/settings/keys, copy it (it is shown once) and paste it into the setup page. Do not use the key from the welcome screens: it ends after 180 days.

   The page tests the key and shows **Connected** when the bot can use it. With OpenRouter the models are already chosen. With another company's key, also press **Use {name}'s recommended models** and then **Use these models** (the company's name stands where `{name}` is). Anthropic has no embedding or picture model, so memory search by meaning and pictures need a second key. Tell me that the bot stops at the monthly budget, $10 unless I change it under **Costs & limits**.
3. **Discord**: these steps in the [Discord Developer Portal](https://discord.com/developers/applications), in this order:
   1. Sign in, **New Application**, type a name (it becomes the bot's name), **Create**. A new application already has its bot.
   2. On the left choose **Bot**. Under **Privileged Gateway Intents** turn on **Message Content Intent** and press **Save Changes**. Leave the other two off. Without it the bot cannot read or remember the conversation.
   3. On the same page **Reset Token** → **Yes, do it!** → **Copy**. Discord may ask for my password or a 6-digit code. The token is shown once; I tell nobody.
   4. I paste it on the Discord page of the setup and press **Save and enable**.
   5. When the page offers **Restart now**, I press it.
   6. **Open the invite in Discord**, pick the server, **Continue**, **Authorize**. Only servers that I own or may manage (Manage Server permission) are listed. The invite never asks for Administrator.
4. **First room**: the channel, when the bot answers there, and the names it listens to. Saving the room approves its server; a server that I add later waits until I press **Approve** under **Servers & rooms**. What is said in the room is stored on this computer, so tell the people there.
5. **Say hello**: in Discord I type `@`, pick the bot and write hello. The page shows when it has answered, and if it has not, why not. The switch for starting with the computer is here too.

If I only want to look around first, tell me about **Try practice mode** on the first screen: sample data, no key, no Discord, no cost.

### 7. Start automatically

On a desktop, **ASK** me first; it does the same as the switch on the last setup page. On a headless server it is part of the installation: without it the bot stays off after a reboot.

```bash
masamong autostart on
```

What `autostart on` may say:

- On a Linux server it says `Masamong now starts by itself when this server starts.` The bot then also keeps running after I log out.
- Where only an administrator may allow that, it prints `sudo loginctl enable-linger` with my user name. Without it the bot stops when I log out. **ASK** me before you run it: it needs administrator rights.
- Without systemd (Alpine, FreeBSD, some containers) it fails and prints a line to add with `crontab -e`: `@reboot <full path>/masamong start`.
- If systemd does not know this login, it says so: log in directly as that user (`ssh user@server`, not `su` or `sudo -i`) and run it again.
- In WSL it says that WSL stops when its windows are closed: use the Windows installer instead.

## When you are done

Tell me, in short:

- where Masamong was installed and where its data folder is (`masamong status --output json` shows `data_root`), and whether you changed my shell profile (which file),
- how to open the console again (the Masamong entry in the Start menu, applications menu or `~/Applications`, or `masamong open`; for a server `masamong connect user@server`),
- that the bot answers only while the computer is on and awake,
- how to update later:
  - release install (A): console → **Maintenance** → **Update now**, or run the step 3A command again; a running service restarts on the new version,
  - source build (B): `cd ~/masamong2 && git pull && ./install.sh` (Windows: `git pull`, then `install.ps1`); a running service restarts on the new version,
- how to stop or remove it: `masamong stop` and `masamong autostart off` pause it; [Remove Masamong completely](https://github.com/kim0040/masamong2/wiki/Installation#remove-masamong-completely) has the steps to remove it, including its data. Never run those unless I ask,
- that every outside API is billed to my own keys, and where to set the monthly budget (console → **Costs & limits**),
- that I should tell the people in a room before the bot remembers their conversation.

EXECUTE NOW: Start with step 1 and work through the TODO list in order, showing me each command before you run it.
