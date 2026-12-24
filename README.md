# Masamong 2

**English** | [한국어](README.ko.md) | [日本語](README.ja.md) | [简体中文](README.zh-Hans.md) | [Español](README.es.md)

![License: MIT](https://img.shields.io/badge/license-MIT-blue) ![macOS · Windows · Linux · FreeBSD](https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux%20%7C%20FreeBSD-lightgrey) ![Discord bot](https://img.shields.io/badge/Discord-bot-5865F2)

![Masamong](assets/brand/deploy/readme-banner-en.png)

**Masamong is an AI bot that hangs out in your friends' Discord server.** It remembers what was said in the room and answers questions like "where did we decide to go camping?" the way a friend would, and it looks up the weather, stock prices, exchange rates, places to eat and the news in the middle of a conversation. You set it up in a web console that only opens on your own computer.

In short:

- **Talks like a friend** — a persona and reply rules for each room
- **Remembers the room** — live Discord messages and imported KakaoTalk chats; each room searches only its own memory
- **Looks things up** — weather, warnings and earthquakes (Korea), stocks, exchange rates, web search, places, pictures, polls, summaries
- **Personal helpers** — reminders, a morning fortune DM, school notice subscriptions (Korean universities)
- **Keeps costs in check** — a monthly budget and per-tool, per-person limits
- **Runs on your machine** — you install your own copy and use your own API keys (the passwords of the AI services); the console binds to `127.0.0.1`, and practice mode lets you look around for free

![Home: service, Discord, database, model and memory status, this month's spend](docs/images/readme/en/home.png)

Version: `1.15.0`

**Contents**: [What you need](#what-you-need) · [Getting started](#getting-started) · [If something does not work](#if-something-does-not-work) · [What it does](#what-it-does) · [Screenshots](#screenshots) · [Using it in Discord](#using-it-in-discord) · [Costs and outside services](#costs-and-outside-services) · [Update and uninstall](#update-and-uninstall) · [Docs](#docs) · [For developers](#for-developers) · [Install with AI](#install-with-an-ai-coding-agent) · [License](#license) · [Disclaimer](#disclaimer)

## What you need

- **A computer that stays on.** The bot answers only while this computer is on and awake. A PC at home, a Mac, a small Linux server or a Raspberry Pi (2 or newer, or Zero 2 W) is enough: 1 core, 512 MB of memory, 1 GB of disk.
- **A Discord server you may add a bot to.** You own it, or you have the Manage Server permission there.
- **An AI key with a few dollars on it.** OpenRouter is the easiest: one key does everything. You pay in advance; the smallest top-up is $5 (about $5.80 by card, before tax). A reply usually costs less than one cent, and the bot stops at your monthly budget ($10 unless you change it).

Masamong itself is free. To look around first, practice mode needs no key and no Discord.

## Getting started

### Quick install

Follow the part for the computer that will run the bot. You need no Git, no Go and no administrator rights.

#### Windows 10 or 11

1. Press the Windows key, type `powershell` and press Enter. (Not Command Prompt: the line below does not work there.)
2. Copy this line, right-click in the window to paste it, and press Enter.

   ```powershell
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

3. Wait a minute or two. The setup page opens in your browser. If it does not, type `masamong open` in the same window.

Rather not type? Download [masamong_windows_amd64.zip](https://github.com/kim0040/masamong2/releases/latest/download/masamong_windows_amd64.zip) (for a computer with an ARM processor, `masamong_windows_arm64.zip` from the [Releases](https://github.com/kim0040/masamong2/releases/latest) page), right-click it, choose **Extract All**, open the new folder and the folder inside it, and double-click **Install Masamong**. Windows may ask first, because the file came from the internet: in "Open File - Security Warning" press **Run**, in "Windows protected your PC" press **More info** and then **Run anyway**.

Nothing installed because Windows or an antivirus program stopped it? See [Windows blocks Masamong](https://github.com/kim0040/masamong2/wiki/Troubleshooting#windows-blocks-masamong).

#### Mac (macOS 13 or later)

1. Press Command+Space, type `terminal` and press Return. A window for typing commands opens.
2. Copy this line, paste it with Command+V and press Return.

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. The setup page opens in your browser. If it does not, type `~/.local/bin/masamong open` (in a new window `masamong open` is enough).

#### Linux with a desktop, FreeBSD

1. Open a terminal.
2. Paste this line and press Enter. Do not put `sudo` in front.

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ```

3. The setup page opens in your browser. If it does not, type `~/.local/bin/masamong open` (in a new window `masamong open` is enough).

If `curl` is missing on Debian, Ubuntu or Raspberry Pi OS, run `sudo apt install curl` first (on FreeBSD, as root: `pkg install curl`).

#### A server or a Raspberry Pi without a screen

1. Log in to the server as the user that will run the bot: `ssh user@server`. Log in directly, not with `su` or `sudo -i`.
2. Run these three lines there:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh
   ~/.local/bin/masamong start
   ~/.local/bin/masamong autostart on
   ```

   They install Masamong, start the bot's service, and let it start with the server and keep running after you log out. If the last line shows another command, run that too: some systems leave this setting to an administrator, and a system without systemd needs a line in `crontab -e`.

3. On your own computer, install Masamong too, without its setup page. On macOS or Linux:

   ```bash
   curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --no-open
   ```

   On Windows, in PowerShell:

   ```powershell
   $env:MASAMONG_NO_BROWSER = '1'
   irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1 | iex
   ```

4. Close that window, open a new one and type this, with what you write after `ssh` in place of `user@server`:

   ```bash
   masamong connect user@server
   ```

   The server's console, the settings page, opens in your browser, already signed in. SSH may ask for your password twice. Do the first setup there.

5. When you are done, press Ctrl+C. The bot keeps running on the server, and no port has to be opened.

SSH key files, opening the console with `ssh` alone and error messages: [wiki › Admin console](https://github.com/kim0040/masamong2/wiki/Admin-Console).

---

If the line cannot download (some networks block GitHub's script files), take the file for your system from the [Releases](https://github.com/kim0040/masamong2/releases/latest) page and run the installer inside it, as [wiki › Installation](https://github.com/kim0040/masamong2/wiki/Installation) explains.

The line downloads the release for your system and processor, checks it against the release's `SHA256SUMS` and installs it into your own user folder. On macOS, Linux and FreeBSD it also adds one line to your shell profile if the program folder is not on PATH. Running the line again updates Masamong. Options, such as picking a version: [wiki › Installation](https://github.com/kim0040/masamong2/wiki/Installation#install-options).

### First setup

The setup page is part of the console, which you open without a password or an account. It has five steps:

1. **Basics**: the language the bot answers in. The rest can stay as it is.
2. **AI key**: [make a key and add credit](https://github.com/kim0040/masamong2/wiki/Quick-Start#get-an-ai-key), then paste it into the page. With another company's key than OpenRouter, also press **Use …'s recommended models** and **Use these models**.
3. **Discord**: [make the bot](https://github.com/kim0040/masamong2/wiki/Connecting-Discord#1-make-the-bot), turn on **Message Content Intent**, paste the bot's token (its password) and invite it to your server.
4. **First room**: the channel, when the bot answers there, and the names it listens to.
5. **Say hello**: call the bot in Discord. The page shows when it has answered, and why not if it has not.

To look around first, press **Try practice mode** on the first screen: sample data, no key, no Discord, no cost.

### Say hello

In the channel you picked, type `@`, choose the bot from the list and write hello.

The bot answers only while the computer is on and awake. To have it start again after a restart, turn on **Start when I log in** on the last setup page (on a server: **Start with the server**), or run `masamong autostart on`.

To open the console again, use Masamong in the Start menu (Windows), in the applications menu (Linux) or in the Applications folder of your home folder (Mac), use its icon next to the clock or in the menu bar, or type `masamong open`. For a server, type `masamong connect user@server` on your own computer.

### If something does not work

- **`masamong` is not found:** open a new terminal window, or use the full path: `~/.local/bin/masamong open` (Windows: `& "$env:LOCALAPPDATA\Programs\Masamong\masamong.exe" open`).
- **The bot says nothing:** in the console open **Servers & rooms**, then your room, and press **Why no answer?**
- **The console does not open:** run `masamong open` again (for a server: `masamong connect user@server`).
- **Anything else:** run `masamong doctor`, look in [Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting), then [open an issue](https://github.com/kim0040/masamong2/issues/new/choose). Never put a key or token into an issue.

> Using Claude Code, Codex or another coding agent? [Let it install Masamong](#install-with-an-ai-coding-agent).

## What it does

- **Talks like a friend**: each room gets a persona (casual, polite, or your own) and a reply rule (every message / when called / commands only / off). Korean, English, Japanese, Simplified Chinese and Spanish are built in.
- **Remembers the room**: live Discord messages and imported KakaoTalk chats (CSV) become memory. Each room searches **only the memory attached to it**; other rooms, servers and DMs never mix in. What is not in memory is not made up.
- **Tools**: weather (KMA in Korea, Open-Meteo elsewhere), automatic earthquake and weather-warning posts (Korea), stock quotes, exchange rates, web search, places in Korea (Kakao Map), link reading, pictures, polls, channel summaries, top talkers. The bot calls them on its own in conversation, or you use commands like `!weather London` or `/weather`. When a tool has no answer, the bot carries on talking instead of showing an error card.
- **Personal helpers**: reminders ("remind me tomorrow at 3", confirmed before scheduling), a morning fortune DM, school notice subscriptions (Korean universities). The fortune and the notices each need the person's own consent, which can be withdrawn and deleted at any time.
- **Korea-only parts**: warnings and earthquakes (KMA), place search (Kakao Map) and school notices cover Korea only. An instance set up in another language and time zone starts with warnings and school notices off; turn them on in **Tools → Feature switches**. Weather, stocks, exchange rates and web search work everywhere.
- **Chiming in** (optional): the bot can step in on unanswered questions or plans. Off / log the decision only / actually speak.
- **Cost control**: monthly budget, daily limits per tool and per person, a cost ledger per model. It stops at the budget.
- **Console**: status checks, conversation history (why the bot answered the way it did, step by step), logs, backup and restore, diagnostics. It binds to `127.0.0.1` only; reach a remote server through an SSH tunnel.
- **Practice mode**: look around with sample data, no keys, no cost.

## Screenshots

| First setup | Home |
|---|---|
| ![First setup: basics, AI key, Discord, first room, say hello](docs/images/readme/en/setup.png) | ![Home: service, Discord, database, model and memory status, this month's spend](docs/images/readme/en/home.png) |
| **Answer lab** — ask with a room's settings, see the evidence, cost and timing | **Memory** — search what the bot remembers, correct or exclude it |
| ![Answer lab](docs/images/readme/en/lab.png) | ![Memory](docs/images/readme/en/memory.png) |
| **Room settings** — when to reply, persona, extra rules, test before saving | **Tools** — weather, alerts, stocks, FX, search, places: on/off and limits |
| ![Room settings](docs/images/readme/en/room.png) | ![Tools](docs/images/readme/en/tools.png) |

All screenshots are from **practice mode** (a sample chat between four made-up people, invented numbers, an offline mock model). No real person's conversation is shown. See the [five-language screenshot gallery](docs/images/readme/README.md) for every localized view.

## Add memory (optional)

In **Memory blocks → Import a KakaoTalk chat**, upload a KakaoTalk chat export (CSV): preview → estimated time and cost → background indexing, then attach the block to a room. Discord messages are remembered from the moment the bot joins, and up to 7 days missed while it was off are filled in. Tell the people in a room before you import their conversation.

## Using it in Discord

Just talk to it, for example "will it rain in Seoul this weekend?" or "who said they would bring the tent?" (depending on the room's reply rule you may need to mention it with `@`).

Commands work too. Prefix commands need the Message Content Intent. The prefix words follow the bot's language (English shown).

| Prefix | Slash | What it does |
|---|---|---|
| `!weather Paris` | `/weather` | Current weather and a forecast up to 14 days (rough beyond a week) |
| `!alerts` | `/alerts` | Weather warnings, earthquakes |
| `!quote AAPL` | `/quote` | Stock quote |
| `!fx yen 50000` | `/fx` | Exchange rates: no option shows the main currencies in your home currency (the currency of your region); `currency` (code or name) shows its value in your home currency and the main ones; `base` shows the main currencies valued in that currency (with `currency`, those two against each other in both directions: `!fx usd eur`); add an `amount` to convert it |
| `!search …` | `/search` | Web search |
| `!places Seongsu cafe` | `/places` | Find places in Korea (Kakao Map) |
| `!image …` | `/image` | Draw a picture |
| `!poll question \| a, b` | `/poll` | Discord poll |
| `!summary` | `/summary` | Summarize recent conversation |
| `!ranking` | `/ranking` | Who talked most in this room |
| `!remind …` | `/remind` | Set a reminder |
| `!fortune` | `/fortune` | Today's fortune |
| `!help` | `/help` | Commands available right now |

Full list and renaming: [wiki › Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits).

## Costs and outside services

Masamong itself, its database (SQLite), the console, backups, keyword search and practice mode are **free**, with no subscription. You only pay for **outside APIs you connect**, directly to those companies.

| Used for | Service | Key | Good to know |
|---|---|---|---|
| Chat, memory indexing, pictures | OpenRouter, Gemini, OpenAI, Anthropic, CometAPI, NanoGPT and other OpenAI-compatible services | yes | Pay per use. Gemini has a free key with daily limits, but Google uses free-tier chats to improve its products. Anthropic needs a second key for memory search by meaning and for pictures |
| Weather, warnings, earthquakes in Korea | KMA (Korea Meteorological Administration) | yes (free) | Without a key, Korean weather comes from Open-Meteo; warnings and earthquakes need the key |
| Weather elsewhere | Open-Meteo | no | The free API is **non-commercial only**; credit required (CC BY 4.0) |
| Places, search | Kakao | yes (free quota) | |
| Web search | Linkup, Tavily, Exa, Serper, Brave, TinyFish or Kakao | yes (one is enough) | Priced per service; some can be started with for free ([Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits)) |
| Stock quotes | Finnhub | yes | **Personal use**; sharing the data with others needs Finnhub's approval |
| Exchange rates | ExchangeRate-API | optional | Works without a key. **No redistribution** of the data |
| Link reading | Jina Reader | no | Off by default; sends the link to an outside service |

A reply usually costs less than one cent. What a month comes to depends on how much people talk and on web searches; **Costs & limits** in the console shows it day by day, and the bot stops at the monthly budget ($10 unless you change it).

A tool without its key acts as if it were off, and the bot just says that feature is not available. For services with data-sharing terms (stocks, FX), check whether posting their data in a shared room is allowed ([backlog › outside service terms](docs/BACKLOG.md#2-외부-서비스-약관), Korean).

## Supported platforms

| OS | Architectures |
|---|---|
| macOS 13 or later | arm64, amd64 (menu bar icon) |
| Linux | amd64, arm64, armv7 (32-bit Raspberry Pi), riscv64 |
| Windows 10 or later | amd64, arm64 (notification area icon) |
| FreeBSD | amd64, arm64 (service and console, no icon) |

A Raspberry Pi needs to be a 2 or newer, or a Zero 2 W (not a Pi 1, Zero or Zero W).

Keys and tokens typed in the console go into the macOS Keychain, **Windows Credential Manager**, or on Linux and FreeBSD an owner-only file (`0600`) in the data folder. Those files are protected by permissions only, not encrypted; on Windows, a data folder given with `--data-root` is also locked down to your account, SYSTEM and Administrators. `MASAMONG_SECRET_STORE=file` forces files everywhere. Config files, logs and backups never contain a key, only a reference to it.

## Update and uninstall

**Update:** console → **Maintenance** → **Update now**, or run the install line again. A running bot restarts on the new version.

**Stop for a while:** `masamong stop` and `masamong autostart off`.

**Uninstall** on macOS, Linux and FreeBSD:

```bash
curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --uninstall
```

On Windows, in PowerShell:

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/kim0040/masamong2/main/install.ps1))) -Uninstall -RemoveKeys
```

This stops the bot and removes the programs. Your data folder stays, with your backups inside it: macOS `~/Library/Application Support/Masamong`, Linux and FreeBSD `~/.local/share/masamong`, Windows `%APPDATA%\Masamong`. `-RemoveKeys` also deletes the API keys and the bot token that Masamong saved in Windows; leave it out to keep them. To remove everything, follow [Remove Masamong completely](https://github.com/kim0040/masamong2/wiki/Installation#remove-masamong-completely).

## Docs

The wiki is in English and Korean; the other documents are in Korean.

- [Wiki (English)](https://github.com/kim0040/masamong2/wiki/English) — installation, quick start, Discord, memory blocks, tools and limits, configuration reference, troubleshooting (source: [docs/wiki](docs/wiki/English.md))
- [Screenshot gallery](docs/images/readme/README.md) · [Docs index](docs/README.md) · [Backlog](docs/BACKLOG.md) · [Repository map](docs/REPO_MAP.md)
- [Memory operations](docs/memory-operations.md) · [Tools and languages](docs/tools-and-languages.md) · [Raw data policy](docs/RAW_DATA_POLICY.md)

## For developers

### Install with an AI coding agent

Using Claude Code, Codex, Cursor, Gemini CLI or another coding agent? Paste this prompt into it. It installs Masamong on that computer by following [INSTALL.md](INSTALL.md): by default the release download, which needs no Git or Go. It shows each command before running it and asks before installing anything it needs, such as Git and Go for a source build.

```text
Install Masamong for me. First read https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md in full, then follow it step by step on this computer. Never ask me to paste a Discord token or an API key into this chat; I will type those into the Masamong console myself.
```

The same from a terminal, in one line, in bash or zsh (in PowerShell, `$(curl …)` does not work: put the prompt text above in quotes after `claude` or `codex`):

```bash
claude "$(curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/INSTALL.md)"     # Codex: codex "$(curl -fsSL …)"
```

For Gemini CLI, Cursor and other agents, paste the prompt into the agent's chat.

INSTALL.md is plain-text instructions you can read before handing it over. Keys always go into the console, never into the chat. The console keeps them in the macOS Keychain, in Windows Credential Manager, or in an owner-only file on Linux and FreeBSD.

### Build from source

Only needed to change the code. It takes Git and Go 1.27 or later (macOS: `brew install git go`, plus `xcode-select --install` for the menu bar icon; Windows: `winget install Git.Git GoLang.Go`, then a new PowerShell; Linux: the distribution's Go is often too old, so take it from https://go.dev/doc/install).

```bash
git clone https://github.com/kim0040/masamong2.git
cd masamong2
./install.sh      # macOS, Linux, FreeBSD; on macOS, --app also builds ~/Applications/Masamong.app
```

On Windows, run `powershell -ExecutionPolicy Bypass -File .\install.ps1` in place of `./install.sh`.

To update, run `git pull` and then the install script again; a running service restarts on the new version. To uninstall, run `./install.sh --uninstall` (Windows: `install.ps1 -Uninstall`); data stays. For a second, separate instance: `masamong --data-root <folder> open`.

### Development

```bash
go test ./... && go vet ./...
python3 scripts/license_audit.py
make ui        # after changing the console: rebuild ui/dist (commit it too)
make try       # run a test instance separate from your real one (~/.masamong-try)
               # Windows: powershell -ExecutionPolicy Bypass -File .\start-test.ps1 (flags -Reset -Check -Stop)
```

Code layout and rules: [CONTRIBUTING.md](CONTRIBUTING.md) and [wiki › Development guide](https://github.com/kim0040/masamong2/wiki/Development-Guide). Never commit or post real conversations, user IDs, keys or production databases. Report security problems to the contact in [SECURITY.md](SECURITY.md).

## Contributors

- **Hyeonmin Kim (김현민)** — author · [mini0227kim@gmail.com](mailto:mini0227kim@gmail.com)

Masamong is a spare-time project by a university student, built and looked after between classes and everyday life. It is used every day with friends and improved whenever there is time, but it has not been through the polish of a company product — you may run into rough edges, missing conveniences or slow replies. It is shared in the hope that you find it useful anyway.

Bug reports and ideas are welcome as issues; replies may be slow, but every one is read.

> Masamong 2 is the successor to [Masamong](https://github.com/kim0040/masamong) (Python, 2025–2026; archived). It carries over that bot's features and lessons, rebuilt in Go. The original Masamong stopped receiving support and updates on 2026-10-13, and its personal settings can be imported ([how](docs/STORAGE.md#이전-봇-개인-설정-가져오기-migrationapply)).

## License

Masamong's code and docs are released under the [MIT License](LICENSE): anyone may use, change and redistribute them for free, keeping the copyright and license notice.

- Every third-party library, font and icon set shipped with it is under a free, redistributable license (MIT, BSD, Apache-2.0, ISC, MPL-2.0, SIL OFL 1.1); none is paid, non-commercial, GPL or AGPL. The MPL-2.0 MySQL driver is used unmodified and its source location is noted. See [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md), [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt) and the [license audit](docs/license-audit.md).
- The mascot and banner art were made with AI image generation (Grok, OpenAI) and then edited. Credits are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md#brand-artwork).
- The MIT License covers the **code**. Data from outside APIs, and the use of those services, fall under each company's own terms (see [Costs and outside services](#costs-and-outside-services)).

## Disclaimer

- **This is a personal project.** Masamong is built and maintained by one person in their spare time, not by a company or organization. There is no promise of support, updates or security fixes.
- **It is provided as is.** As the MIT License says, there is no warranty of any kind, and the author is not liable for any harm from using it (lost data, unexpected API bills, suspended accounts, and so on).
- **AI answers can be wrong.** Do not use the bot's answers, including stock prices, exchange rates, news and fortunes, for investment, health, legal, safety or other important decisions. Fortunes are for fun.
- **Disaster posts do not replace official alerts.** Earthquake and weather-warning posts can be late or missing. Get safety information from official channels (emergency alerts, the national weather service).
- **You pay your own costs.** Every outside API is called with the installer's own keys and billed to them. The budget limit helps but cannot guarantee a provider will not charge more. Keeping keys safe is your responsibility.
- **Conversation records and personal data are the operator's responsibility.** Masamong stores room conversations and uses them as memory. Whoever installs it must tell the people in the room and get their consent, and must follow the applicable laws (such as personal-data protection laws) and the terms of Discord, KakaoTalk and the other services. The consent-withdrawal and deletion features help, but do not replace legal duties.
- **Follow each outside service's terms yourself.** Some free APIs are non-commercial only or forbid sharing their data. For a public bot or commercial use, check each service's terms.
- **Trademarks**: Discord, KakaoTalk, Kakao Map and the names of the AI and data services belong to their owners. Masamong is not affiliated with, sponsored or endorsed by any of them.
