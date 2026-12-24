# Troubleshooting

[한국어](https://github.com/kim0040/masamong2/wiki/문제-해결) | **English**

Three things to try first:

1. In the console, open the room under **Servers & rooms** and press **Why no answer?**.
2. Look at the notices on the console's **Home**.
3. In a terminal, run `masamong doctor`. It lists what needs attention, the worst first (`--all`: every check). `masamong status` says whether the background service is running.

The console's **Conversations** page shows how a reply was made, or why a message was skipped.

If the console shows "recovery required", go to [that section](#the-console-shows-recovery-required-maintenance-mode). `masamong status`, `masamong runtime status` and `masamong doctor` say so too (`maintenance:true`), and `masamong open` opens the recovery page.

After an update or a restore the service can take several minutes to start. If `masamong status` says that it is starting (`starting:true` in JSON), wait: do not end the process by force or start another one. `masamong start` and `masamong open` wait until the console answers. If the start fails, `logs/daemon.log` holds the reason.

## In the first hour

| What you see | What to do |
|---|---|
| The terminal says `masamong` is not found (or "is not recognized") | Open a **new** terminal window. Or give the full path: `~/.local/bin/masamong open` on macOS, Linux and FreeBSD, `& "$env:LOCALAPPDATA\Programs\Masamong\masamong.exe" open` in PowerShell |
| `irm` is not recognized | You typed the Windows install line into Command Prompt (the line starts with `C:\...>`). Open the Start menu, type `PowerShell`, open it and paste the line there |
| The setup page did not open after installing | Open **Masamong** in the Start menu (Windows), in the applications menu (Linux) or in the Applications folder of your home folder (Mac). Or type `masamong open`, in the window you installed in on a Mac or Linux `~/.local/bin/masamong open`. On a server without a screen, run `masamong connect user@server` on your own computer |
| "Run this without sudo" | Run the install line again as your own user, without `sudo` |
| `curl: command not found`, or "This needs curl or wget" | `sudo apt install curl` (Debian, Ubuntu, Raspberry Pi OS), then run the install line again |
| "The download did not work" | Check the internet connection and run the same line again. Where GitHub is blocked, download the files from [Releases](https://github.com/kim0040/masamong2/releases) instead ([Installation](https://github.com/kim0040/masamong2/wiki/Installation)) |
| "Windows or your antivirus did not let … start", or "masamongd.exe is missing from …" | See [Windows blocks Masamong](#windows-blocks-masamong) |
| "An earlier installation was interrupted, and the file … is still in use" | Close Masamong (icon next to the clock, **Stop Masamong**) or restart the computer, then run the same line again |
| "Masamong is being installed or removed in another window" | Wait until the other window is done |
| "The folder … has files in it that are not from Masamong" | Look at what is in that folder. To install into it anyway, type `$env:MASAMONG_FORCE = '1'` and run the same line again |
| "PowerShell runs only approved scripts on this computer" | Ask the person who manages the computer |
| The key is accepted, but "this account has never bought credit", or the bot stops soon | [Add credit](https://openrouter.ai/settings/credits), then press **Check again** ([AI key](https://github.com/kim0040/masamong2/wiki/Quick-Start#get-an-ai-key)) |
| The setup page says the bot cannot read the conversation, or cannot connect | In the [Developer Portal](https://discord.com/developers/applications) open your application → **Bot**, turn on **Message Content Intent**, press **Save Changes**, then **Check again** |
| The bot shows as offline in Discord | Is its computer on and awake? Run `masamong status`; if it is stopped, `masamong start`. Then look at **Connections → Discord** |
| The bot is online but silent | Press **Why no answer?** on the room's page. A channel that is not saved as a room answers commands only. In a "When mentioned" room, call it by name or @mention it |
| The bot answers twice | Two computers run with the same bot token. On the old one run `masamong stop` and `masamong autostart off` |
| The bot is gone after the computer restarted | Turn on **Start when I log in** (on a server **Start with the server**) under **Maintenance**, or run `masamong autostart on`. If it shows a command that begins with `sudo loginctl enable-linger`, log in to the server with `ssh` and run it there once. If it is on already and the bot still stays off, run `masamong autostart off` and then `masamong autostart on` |
| The console is in another language | Press the button with a sun, a moon or a monitor at the top right and choose under **Language** |

## Windows blocks Masamong

The programs are not signed yet, so Windows or an antivirus can stop or remove them. You then see one of these:

- From the installer: "Windows or your antivirus did not let masamong.exe start, so nothing was installed."
- From Masamong later: "masamongd.exe is missing from (folder). An antivirus program may have removed it."

**With Microsoft Defender:**

1. Open **Windows Security** (type it in the Start menu).
2. Choose **Virus & threat protection**, then **Protection history**.
3. Open the entry about Masamong and choose **Actions → Allow**.
4. Run the install line again.

**With another antivirus:** open its quarantine list, allow Masamong there, and install again.

**Where one program cannot be allowed:** with Smart App Control on, with Windows in S mode, or on a computer that a school or company manages. Use another computer, or ask the person who manages this one.

**"Open File - Security Warning"** and **"Windows protected your PC"** appear only when you double-click a file you downloaded yourself. In the first press **Run**; in the second press **More info**, then **Run anyway**.

## The bot does not answer

Start on the room's page: open it under **Servers & rooms** and press **Why no answer?**. It names what keeps the bot silent there (connection, permissions, reply mode, pause, limits and budget, model settings) and links to where each is changed. In a terminal: `masamong channels why --guild_id <server ID> --channel_id <channel ID>`. It checks the room only; why one message got no answer is in **Conversations**.

To copy the IDs: in Discord open **User Settings → Advanced** and turn on **Developer Mode**, then right-click the server icon (**Copy Server ID**) and the channel (**Copy Channel ID**).

If that does not explain it, go through this list in order:

| Check | Cause and fix |
|---|---|
| Connection to Discord | **Connections → Discord** should say "connected". If not:<br>Token refused: **Reset Token** in the portal and put the new one in.<br>Intent off: turn on **Message Content Intent** in the portal, then restart.<br>Keeps trying: check the internet; it reconnects by itself. [Details](#details-the-connection-to-discord) |
| Server waiting for approval | A server added later waits until you press **Approve** under **Servers & rooms**. Until then the bot answers nothing there |
| Reading messages | Without **Message Content Intent** (in the portal) and `discord.message_content: true`, the bot answers only @mentions, replies that ping it, DMs and slash commands. It does not hear its name or `!` commands, and remembers no conversation |
| Room reply mode | Under **Servers & rooms**, the room should be **When mentioned** or **Every message**. With **Commands only** or **Off**, ordinary chat gets no reply. A channel that is not saved as a room behaves like **Commands only** |
| Calling it | In a **When mentioned** room it answers only to a name in `instance.bot_names`, an @mention, or a reply to its own message |
| Discord permissions | Under **Servers & rooms → the room → Access**, check the required permissions (View Channel, Send Messages, Embed Links, Read Message History) |
| Paused | A "Paused" banner at the top means everything is paused; resume it (`masamong runtime pause --paused false`) |
| Limits or budget | In **Conversations**, a result of "Limited" or "Over budget" means a daily limit or the monthly budget was hit; review them under **Costs & limits**. The person who addressed the bot gets a neutral notice in their language that does not mention the budget or limit, at most one per channel per minute and one per person in that channel every five minutes. Rooms where replies are off stay silent |
| Edits or deletions not applied | If Home says that edits or deletions of messages "have not reached the database", the database did not take that change, and the bot stays silent only in the rooms of those messages, so that it does not repeat words that were deleted or changed. It tries again by itself. Look for the reason in the log (a full disk, for example), fix it, then press **Try again now** under **Logs & diagnostics → Health check** or run `masamong memory changes retry`. If every room is silent, a record cannot be read: follow section 17 of the [memory operations document](https://github.com/kim0040/masamong2/blob/main/docs/memory-operations.md) |
| Room queue full | `too many replies waiting in this channel` in the log means a burst in one room ([Concurrency and performance](https://github.com/kim0040/masamong2/wiki/Concurrency-and-Performance)) |
| Model API errors | Look for provider errors (401 Unauthorized, 429 rate limit, …) in the turn details, and check the key under **Connections → Models**. In the console's API a missing or refused key, or a provider that is not connected, is answered as HTTP 424 (not 502, which stays for a provider that really failed to answer) |

## Slash commands (`/`) do not show in Discord

- New commands usually appear at once. If they do not, reload Discord (Ctrl+R, on a Mac Command+R).
- Check `discord.register_commands: true`.
- Commands of disabled tools are removed from the list on purpose.
- If `instance.expected_bot_id` does not match the connected bot, registration is refused (see the log).

## The bot only says "that's not available right now", or cannot do weather, stocks or search

That tool has no API key, hit its daily limit, or its provider is not answering. The console's **Tools** page shows whether each tool can answer now and why (no key, limit, practice mode, …); **Connections** shows the keys and today's usage. Korean weather still works without a KMA key, via Open-Meteo.

What the bot does then:

- In conversation it says in a word that it is not available right now, without operator details such as keys, settings or error codes, and carries on. It never makes values up.
- When a **command** such as `!시세` or `/places` has no answer, the same message carries on as a conversation instead of ending on an error card. The failed tool is not tried again; the bot may use another (a web search instead of a quote) or just reply. Permission refusals, rooms with replies off, and private commands keep the card.
- `!도움말` (help) and "what can you do?" list only tools that can answer now.

## Replies are slow

In **Conversations**, look at each step's time (planner, tools, memory search, reply):

- **The reply model is slow**: usually the provider's latency. Switch to a faster model (e.g. `deepseek-v4.1-flash`) or check the provider's status.
- **Memory search is slow**: that is the rerank call; `memory.retrieve: hybrid` skips it and is much faster.
- **A model hangs**: every role has a time limit (default 30 seconds for the planner, 90 for the reply); past it, the other chat model takes over. An empty reply also counts as a failure and goes to the other model. For models that think for a long time, raise **Time limit (seconds)**: click the model's price under **Connections → Models** (`models.<role>.timeout_seconds`, 5–600).
- **Only slow when many rooms are busy**: raise `limits.max_concurrent_turns` (check the provider's rate limit first).

## Model costs are higher than expected

- **Costs & limits** shows spend by kind (replies, embeddings, summaries, rerank).
- Most indexing cost is summaries; `memory.summaries: false` runs on embeddings only.
- For `always` rooms, set a cooldown (e.g. 3 s) and a per-person daily limit (e.g. 200) on `chat.respond` ([Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits#usage-limits)).
- `limits.monthly_budget_usd` caps the month's spend; replies pause when it is reached. If a one-time setup cost used this month's budget, reset the count on **Costs & limits**; daily history remains and provider usage or key limits do not change.

## The console does not open

- `masamong open` starts the background service if it is stopped and opens a one-time sign-in link. If no browser opens, copy the link printed in the terminal into a browser.
- The console opens only on the computer Masamong runs on (`http://127.0.0.1:8787`); no other computer can reach it.
- For a remote server, run `masamong connect user@host` on your computer. If `masamong` is not on the server's standard PATH, give its full path with `--remote_command`. A separate SSH key file, opening it with `ssh` alone, and a fix for each error message are in [Admin console › Opening the console of a remote server](https://github.com/kim0040/masamong2/wiki/Admin-Console).
- If the interface does not render, the light page `http://127.0.0.1:8787/lite` still says what needs attention and whether Discord and the chat model are there, and can pause replies or restart the service.
- If port 8787 is taken, the service takes a free local port by itself (a warning in the log says so) and `masamong open` finds it; the address is also in `daemon.json` in the data folder. To pin a port, set `admin.web.bind` to another local one (e.g. `127.0.0.1:8790`).
- If the console asks you to sign in again (after "Log out", or when the session ended), its sign-in screen shows the command to run for your system: `masamong open` in bash or zsh, or `& "C:\...\masamong.exe" open` for PowerShell with a `cmd.exe` form beside it. The token itself is the file `admin/web-token` in the data folder (`%APPDATA%\Masamong\admin\web-token` on Windows; `masamong admin token` prints it). The light `/lite` page signs in with a form that sends the token in the request body, not in the address, so it stays out of the browser history and logs.

## On Windows

| Symptom | Cause and fix |
|---|---|
| A downloaded `install.ps1` "cannot be loaded because running scripts is disabled" | Run it as `powershell -ExecutionPolicy Bypass -File .\install.ps1` |
| The installer stops with "tray or daemon processes did not exit" | Something still holds `masamong.exe` or `masamongd.exe`. Stop the service (`masamong stop`), close the tray icon, check Task Manager for `masamong`/`masamongd`, then run it again. The installer waits up to 45 seconds first |
| A key set with `$env:MASAMONG_..._KEY` or `setx` is not found | Variables only reach processes **started after** they were set. Run `masamong stop`, then `masamong start` from the window that has the variable, or set it for your user with `[Environment]::SetEnvironmentVariable('NAME', 'value', 'User')` and start the service from a new window. A service started from the tray icon or at login does not see variables set in a terminal; typing the key into the console avoids all of this |
| Reminders or daily limits are off by nine hours | The programs carry their own IANA time zone database, so this should not happen on a current version. `masamong doctor` lists an `i18n.timezone` or memory time zone that cannot be loaded; correct the name. If you run an older version, update |
| The tray icon is still there after `masamong stop` | On current versions `masamong stop` also closes the tray of that data folder. With an older version, quit it from the icon's menu or end `masamong.exe` in Task Manager |
| Where did my key go? | Keys typed in the console go to Windows Credential Manager (an entry `masamong/<account>`; you can see it under Control Panel → Credential Manager → Windows Credentials). If you set `MASAMONG_SECRET_STORE=file`, they go to a file under `%APPDATA%\Masamong\secrets` instead. Existing `keychain:` and `file:` references keep working |
| `--data-root` on another drive or a shared folder | The service restricts the folder to your account, SYSTEM and Administrators when it starts. If setting that fails (for example on a folder that has no Windows permissions, such as some network shares) it prints why and does not start; use a local NTFS folder |
| Windows `doctor` keeps showing a child permission warning | The ACL migration marker is written only after every child is protected. The daemon retries incomplete migrations on each start, and `doctor` keeps the data-folder attention item until the failing child can be protected. A data root that is itself a junction (for example, `mklink /J` to another drive) is supported; reparse points inside it are skipped |
| Pasting a command from the console fails | The console shows the command for PowerShell (`& "C:\...\masamong.exe" ...`) and, when it differs, for `cmd.exe`. Use the form that matches the window you are in |

## The console shows "recovery required" (maintenance mode)

A restore, reset or program update could not be finished. The daemon does not open the database, so the bot, schedulers and memory workers stay off; the daemon itself remains available and serves a **localized, human-readable recovery page** at the usual console address (`127.0.0.1:8787`, or a free local port if that one is taken). `masamong open` and **Open console** in the icon's menu reach this page. `masamong status` reports the daemon as running at the recovery address (`ready:false` in JSON), with `maintenance:true` and a one-line `message`; `masamong runtime status` includes the same fields. `masamong doctor` also explicitly reports maintenance. The page explains what happened and lists only the recovery commands that fit that state; raw technical errors stay in the log. It answers loopback Host names and refuses cross-origin writes.

1. **See what is pending.** `masamong status` shows the daemon is running at the recovery address (`ready:false` in JSON) and includes `maintenance:true` and a one-line `message`. `masamong doctor`, `masamong runtime status` and `masamongd --data-root <folder> --maintenance status` show the operation, phase, completed reset targets and exact `recovery_commands` available for this state. The bot and schedulers remain off.
2. **Stop the maintenance daemon before recovery.** `retry`, `rollback`, `cancel` and `abandon-update` need the data folder to themselves. Run `masamong stop`; it stops the maintenance daemon through its authenticated stop endpoint. The page also prints the matching stop command, including `--data-root` when needed. `status` and `doctor` only read and do not require a stop.
3. **Follow the page's command list.** Run only commands it lists, then start the service with `masamong start`:
   - `retry` resumes an interrupted restore, reset or update.
   - `rollback` restores the previous database and settings, or the old program pair, when rollback is available.
   - `cancel` is for an operation that has not touched live files. An unreadable or old marker is moved aside for inspection only when no recovery files show that data was already moved.
   - `abandon-update` is for a stuck program-update journal after reinstalling Masamong. `masamongd --data-root <folder> --maintenance abandon-update [--yes]` keeps every program file and moves only the journal to `.masamong-update.abandoned-<time>.json`; it deletes nothing. Without `--yes`, type `abandon` when prompted. Old and staged program files remain until that abandoned record is removed.

A reset that has started erasing can only be finished with `retry`; the *Before reset* backup is how to restore the data. If a restore fails during preparation, before moving any live files, Masamong removes its staged copies, records the failure and keeps the bot running on the current data; there is no recovery page to clear. A restore that has committed is still successful if another program holds an old file open: cleanup is retried at startup and hourly, and any remaining files appear in `doctor` until removed. Close a lock holder and retry only when the recovery page lists a command for it.

If the supervisor cannot start a runnable pair of programs after an interrupted update, it stops instead of looping and records the error in `logs/daemon.out`. The previous programs are kept as hidden `.masamong*.exe.old-*` files (`.masamong*.old-*` on macOS and Linux) in the program folder until the new pair is confirmed complete. Reinstalling with `install.sh` or `install.ps1` replaces the programs and never touches the data folder ([Installation](https://github.com/kim0040/masamong2/wiki/Installation)). The commands are listed in [CLI commands](https://github.com/kim0040/masamong2/wiki/CLI-Commands#recovery-commands-masamongd).

## "Already running" or a database lock error

Two daemons are trying to use the same data folder. Check the running daemon's PID with `masamong status`, stop it with `masamong stop`, and start again. After a crash, the file lock is released automatically when the daemon starts again.

## The service restarted by itself, or keeps stopping

A service started from the icon, `masamong open` or `masamong start` runs under a supervisor (`masamongd --supervise`). After an abnormal exit the supervisor restarts it after 1 second and then longer intervals, and the next start records "crash" and the reason (`exit status 2`, `signal: killed`, …) under **Logs & diagnostics → Uptime**. With operator alerts on, a Discord DM arrives too.

After 5 crashes within 10 minutes it assumes the same cause keeps failing and stops restarting. `masamong status` then says in one sentence how often the service stopped, why, and which command helps. If it says that the database is damaged, go on [below](#the-database-is-damaged-and-does-not-open). For another cause:

1. Look at the end of `logs/daemon.out` for `supervisor:` lines and the `panic:` / `fatal error:` lines before them.
2. If it started right after a settings change, roll back with **Maintenance → Settings file & history → Change history** or `masamong config rollback`.
3. Start it again with `masamong start`; the reason it stopped is reported once more as an alert.

## The database is damaged and does not open

When a power cut or a failing disk damages the database file, the service does not start. `masamong doctor` says so, and so does `masamong status` once the supervisor has stopped trying. The backups can still be listed, and one of them can take its place.

```bash
masamong backup list                                        # the backups, and the command that restores the newest one (--output json shows long names in full)
masamong backup verify --name <backup>                      # check that the backup is intact
masamong backup restore --name <backup> --confirm <backup>  # restore it (the name is repeated to confirm)
masamong start
```

- **The damaged files are not deleted.** The database and the settings of that moment move to `damaged/<time>/` in the data folder, and the answer says where that is. They hold conversations: do not share them, and delete them yourself once the bot runs well and you do not need them. A reset erases them too.
- Conversations and settings saved after that backup was made are not in it.
- A file that another program has locked, that you may not read, or a full disk is not damage. Nothing is moved then, and you see the original error.
- On a server where Masamong starts with the server, systemd keeps starting it again: end it before you restore. `systemctl --user list-unit-files 'masamong-*'` shows the name of the service. Run `systemctl --user stop <name>`, restore the backup, and then run `systemctl --user start <name>` in place of `masamong start`.

## "Conflict" when saving settings

Settings were changed first from another browser tab, the CLI or a Discord admin command. This protects you from overwriting someone else's change. Reload to get the latest settings and make your change again. In the console, a draft you were editing is rebased onto the newest settings with your edits on top. From the command line, `masamong config apply --file F --base_revision N` needs the revision your edit started from (`masamong config show` prints it); without it, apply answers `CONFIG_CONFLICT` "expected N got 0" ([Configuration reference](https://github.com/kim0040/masamong2/wiki/Configuration-Reference)).

## Where the logs are

- **Console**: the **Logs** page streams the live log (SSE) and shows past starts
- **CLI**: `masamong runtime logs`
- **File**: `logs/daemon.log` in the data folder (Windows: `%APPDATA%\Masamong\logs\daemon.log`; follow it with `Get-Content "$env:APPDATA\Masamong\logs\daemon.log" -Tail 50 -Wait`). At 10 MiB it rotates to `daemon.log.1` … `daemon.log.5`, so logs stay within about 60 MiB.
- After a crash (panic), `logs/daemon.out` holds the Go stack trace and the supervisor's restart lines (`supervisor:`).
- As a systemd service: `journalctl --user -u masamong-*`
- Logs never contain raw API keys or database passwords.

## Details: the connection to Discord

For the person reading `masamong status`, `masamong doctor` or the log.

| What you see | What it means |
|---|---|
| `discord: pending` with `gateway_connecting` | During startup: waiting for Discord's READY or RESUMED |
| `gateway_retrying`, with a `discord_startup` block (attempt count, last error, next try) | Discord or the network cannot be reached. The bot keeps trying by itself, from 1 second up to 30 seconds apart (up to two minutes while Discord takes each connection and ends it again) |
| `gateway_token_refused`, `discord: error` | The token was rejected. Retries stop: put in a new token, then restart (`masamong restart`) |
| `gateway_intents_refused` (close code 4014), `discord: error` | Masamong reads messages but **Message Content Intent** is off in the portal. Retries stop: turn it on, then restart |
| "Needs a look" under **Connections → Discord → Connection check**; `discord: degraded` (`gateway_stale`) in `masamong doctor` | No heartbeat reply for about two minutes. If it stays that way for a few minutes, restart the bot |

- A connection that drops later is brought back the same way. Reminders, fortunes, notices and alerts carry on without a restart.
- After more than five minutes away, the operators get one message once it is over, and the **Connection check** shows it as the last long outage.
- The bot ends a connection on which nothing at all arrives for 100 seconds, and connects again.
- In a rare case the connection hangs so that the running service cannot open it again. After about ten minutes the service restarts itself (at most once an hour) and tells the operators.
- The age of the last event is only a hint: a long gap on a quiet server is normal.

## FAQ

**Q. Can I run Masamong completely free?**
The programs, the SQLite database, the console, backup and restore, keyword search and practice mode cost nothing. You pay only the outside providers you connect (models, market data, paid search). Weather from Open-Meteo needs no key, but the free API is non-commercial and requires credit (CC BY 4.0). Stock quotes (Finnhub) and exchange rates (ExchangeRate-API) restrict sharing or redistributing their data, so check their terms before using them in a room many people read ([backlog](https://github.com/kim0040/masamong2/blob/main/docs/BACKLOG.md)).

**Q. Can one computer run several bots?**
Yes. Give each a separate data folder (`masamong --data-root /path/...`) and they run as fully separate instances. Give each console its own port (`admin.web.bind`) too.

**Q. Can I use OpenAI, Gemini, or local vLLM/Ollama models besides OpenRouter?**
Yes. Under **Connections**, add Google Gemini, OpenAI or Anthropic and enter its key, then press **Fill roles** and choose the models. Any other OpenAI-compatible address (DeepSeek, a local server, …) is added as **Other OpenAI-compatible** with a name and URL. Gemini and OpenAI have no rerank, so keep only that role on OpenRouter or run without rerank. For self-hosted models, set the token prices to 0 to keep the cost ledger right.

**Q. I entered a key and see "Unable to reach the service".**
The network to the provider is slow or down. Press **Test** again later. A wrong key reads differently: "The service rejected the request. Check the key and permissions.", and the card shows **Key rejected**. Gemini answers a wrong key with HTTP 400, which counts as a rejected key too.

**Q. Web search says "No web search service has a key yet".**
Add one of Tavily, Linkup, Exa, Serper, Brave, TinyFish or Kakao under Connections and enter its key. With several, they are used in the order set under **Tools → Web search**, falling over to the next on failure.

**Q. What happens when many people write at once?**
Requests from different rooms run in parallel in the background; within one room, replies follow arrival order to keep the conversation consistent. See [Concurrency and performance](https://github.com/kim0040/masamong2/wiki/Concurrency-and-Performance).

**Q. Does it run on a Raspberry Pi or similar small boards?**
Yes. 64-bit OSes use `linux_arm64`, 32-bit Raspberry Pi OS uses `linux_armv7`; `install.sh` picks the right build for the CPU. See [Load testing](https://github.com/kim0040/masamong2/wiki/Load-Testing-and-Long-Running) for memory sizing.

## Still stuck?

1. Have ready what `masamong version` and `masamong doctor` print. In the output, replace the names of servers, rooms and people with `***`.
2. Open a [new issue](https://github.com/kim0040/masamong2/issues/new/choose) and pick the form that fits. Questions are welcome in any language.

**Never post** the bot token, API keys, sign-in links, chat messages, backups or database files. If you already posted a token, reset it in the Developer Portal now.
