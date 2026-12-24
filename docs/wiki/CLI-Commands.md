# CLI commands

[한국어](https://github.com/kim0040/masamong2/wiki/CLI-명령어) | **English**

One program, `masamong`, manages the service and every feature. Everything the console does can be done from the command line.

`masamong` alone, or `masamong help` (`--help`), lists the common commands and command groups, through a pipe too. With `--output json` it returns the JSON result instead (`help.version`). A mistyped command gets the closest match (`masamong staus` → `masamong status`); in a pipe or with `--output json` it returns the JSON error `ACTION_UNKNOWN`. None of these opens or creates a data folder, and neither does `masamong version`.

## Common options

| Option | Meaning |
|---|---|
| `--data-root DIR` | The data folder to use (picks the instance) |
| `--output json` | JSON output for scripts; automatic in pipes and with `CI` or `NO_COLOR` set |
| `--locale en` | Language of the messages: `en`, `ko`, `ja`, `zh-Hans` or `es` (below) |
| `--name value` | Command input: the input's name, then its value, e.g. `--dry_run true`, `--guild_id 123`. `--name=value` is the same, and so are `-` and `_` in a name (`--dry-run`). A yes/no input without a value means `true` |
| `--input-file FILE` | For `masamong tools test` only: read its JSON object from a file; `--input-file -` reads it from standard input |

`masamong <command> --help` lists the options of that command.

On a terminal the messages are in the language of your computer: Korean, Japanese, Simplified Chinese or Spanish, otherwise English. `--locale en` changes it. Through a pipe and with `--output json`, `NO_COLOR` or `CI` they are in English, so scripts read the same texts everywhere. The command list of `masamong help` is always in English.

### When a command line has a mistake

- A command that changes something or can cost money runs only when its whole line is understood. An option it does not have, a value that does not fit or an option given twice ends with exit code 2 before anything is opened. The error output names the mistake, the nearest option and the options the command takes. So `masamong memory reindex --dry_rum true` never becomes a real run.
- A command that only reads says which option it ignores and goes on.
- Every command ends with exit code 2 when there is a word too many (`masamong admin token rotat`), a typing mistake in a common option (`--dataroot`), or no value after `--data-root` or `--output`.

### Lists and objects

An input that is a list takes values with commas between them, or a JSON list: `--rooms kakao:friends,kakao:family` or `--operators '["ID"]'`. An input that is an object takes JSON: `masamong channels configure --guild_id G --id C --watch_level '{"목포시":3}'`. Windows PowerShell 5.1 removes the quotation marks inside; write each of them as `\"` there.

Every command returns the same JSON shape:

```json
{"ok":true,"action":"jobs.list","output":{"jobs":[]},"request_id":"cli"}
{"ok":false,"action":"polls.vote","error":{"code":"INVALID_INPUT","message_key":"generic.error","message":"poll not found","retryable":false},"request_id":"cli"}
```

### JSON input and PowerShell

`--input-file` is only accepted by `masamong tools test`; other commands reject it. It reads one JSON object from a file or standard input. This is the easy way on Windows PowerShell, which can strip the quotes out of inline JSON (an invalid inline value is answered with exactly this hint):

```powershell
# a file: UTF-8 (with or without a byte-order mark)
[IO.File]::WriteAllText("$PWD\query.json", '{"region":"Seoul"}')
masamong tools test --id weather.query --input-file query.json
```

```bash
masamong tools test --id weather.query --input '{"region":"Seoul"}'      # bash, zsh: single quotes are enough
echo '{"region":"Seoul"}' | masamong tools test --id weather.query --input-file -
```

The file or input must hold one JSON object. `--input-file` accepts UTF-8 with or without a BOM and UTF-16 little-endian or big-endian when it has a BOM, including files written by Windows PowerShell 5.1. No encoding workaround is needed.

## Service

| Command | What it does |
|---|---|
| `masamong open` | Start the service if needed and open the console in a browser, signed in. If the service is already starting, it waits until the console answers (up to 10 minutes). Where no browser can be opened it prints the address; on a server reached over SSH it also gives the `masamong connect` command for your own computer |
| `masamong setup` | First setup without the console; it says which language, time zone and disaster alerts it chose. The bot's language is that of your terminal (see above). Without `--timezone` a Korean bot gets Asia/Seoul with disaster alerts on, every other one UTC with them off. For example `masamong --locale ko setup --timezone Asia/Seoul --instance name` |
| `masamong start` | Start the service without opening a browser (for servers; on a desktop the icon comes with it). It waits for the console like `open` and says at which address it runs. When another program holds the configured port it says so, with the port it took instead (`open` and `status` too) |
| `masamong status` | Running state (service PID and supervisor PID `supervisor_pid`), or that it is not running and how to start it. In maintenance mode JSON includes `maintenance:true` and a one-line `message`; human output shows that same message. While the service is starting or ending and its console does not answer, it says so (in JSON `running:false` with `starting:true` and a one-line `message`). When the service kept stopping and no longer starts by itself, it says in one sentence how often, why, and which command to use (`message` and `crash` in JSON). An account that may not read the data folder is told so, not that nothing runs |
| `masamong restart` | Restart |
| `masamong stop` | Stop (finishes replies and jobs in progress and waits for the process to end, up to 40 seconds). On Windows it also closes this data folder's tray icon; if the tray cannot close, it warns and still stops the service. While the service is still starting, it says that it cannot be stopped yet and exits with code 1. A service that runs with its console turned off takes no commands: `stop` says so, also with code 1, and you end it where it was started (its service manager, or `Ctrl+C` in its terminal). `masamong status` and the tray icon show it as running (in JSON `running:true` with `console:false` and no address) |
| `masamong connect user@host` | Open a remote server's console through an SSH tunnel. It starts Masamong on the server if needed; SSH may ask for your password twice. It waits up to about 100 seconds for the console and says why when the tunnel is not made or Masamong is not found there. `Ctrl+C` closes only the tunnel. Options `-i` and `-p` (key file and SSH port, as with `ssh`), `--port`, `--remote_command`, `--remote_data_root` ([Admin console](https://github.com/kim0040/masamong2/wiki/Admin-Console#opening-the-console-of-a-remote-server-start-here)) |
| `masamong tray` | Menu bar / notification area icon |
| `masamong autostart on` / `off` | Start at login, or at boot on a server; `masamong autostart` alone says whether it is on. Where it cannot work it fails (exit code 1) and says what to do: on a system without systemd it prints the line for `crontab -e`, and after `su` or `sudo -i` it asks you to log in as the user directly. On a Linux server it also lets the bot run on after you log out; where only an administrator may allow that, it prints the `sudo loginctl enable-linger` line to run once (`notice` in JSON); in WSL it says that WSL stops when its windows are closed |
| `masamong doctor` | Diagnostics (keys, providers, Discord, permissions, storage, time zones). On a terminal it says what needs attention, the worst first; `--all` adds the table of every check. JSON has every item and the same list as `problems`. During Discord startup it reports `pending / gateway_connecting` until READY/RESUMED; while the bot cannot connect it includes the attempt count, last error and next try, and permanent failures such as a rejected token stop retrying. Data-folder warnings appear as `data_folder_warnings` and a `data_folder` attention item. With a restore, reset or update waiting to finish, it says what happened and lists the commands that can work, each with what it does (in JSON, the maintenance fields below). A restore made while the service was stopped has `waiting_for_start:true` until `masamong start` loads it |
| `masamong admin open` | Print a link that signs in to the running console once, within 2 minutes. It opens no browser and starts nothing; `masamong open` does both |
| `masamong admin token` | Print the console sign-in token (the file `admin/web-token` in the data folder) |
| `masamong admin token rotate` | Issue a new sign-in token and print it. The old token, links that carry it, unused one-time links and every console sign-in stop working at once; the tray icon and other `masamong` commands read the new token by themselves |
| `masamong version` | The version of this program (`--version` too). `masamong status` shows the version of the running service |
| `masamong runtime pause` | Pause replies everywhere (`--paused false` resumes; `--scope guild/channel` for part) |
| `masamong runtime status` | Runtime state; in maintenance mode it includes `maintenance:true` and a one-line `message` in JSON, or shows that message in human output |
| `masamong runtime logs` | Recent log lines |

## Settings

| Command | What it does |
|---|---|
| `config show` · `config document` | Current settings |
| `config diff --file F` · `config validate --file F` | Preview and validate a change |
| `config apply --file F --base_revision N` | Apply (recorded as a revision). `N` is the revision the edit started from: `config show` prints `revision`, `config diff` prints `base_revision` ([Configuration reference](https://github.com/kim0040/masamong2/wiki/Configuration-Reference)) |
| `config rollback --revision N` | Go back |
| `config changes` | Change history |
| `config snapshot save/restore/delete`, `config snapshots` | Config snapshots |

## Rooms

| Command | What it does |
|---|---|
| `channels list` | Servers, rooms and their policies |
| `channels configure --guild_id G --id C --respond mention ...` | Room policy |
| `channels view show/attach/detach --guild_id G --channel_id C --block_id B` | Attach memory blocks to a room |
| `channels permissions --guild_id G --channel_id C` | Check the bot's permissions |
| `channels why --guild_id G --channel_id C` | Why the bot does not answer in this room (checks the room's settings only, no model call) |
| `channels invite` | Invite link |
| `channels ops-log` | Room setting history |

## Conversation and memory

| Command | What it does |
|---|---|
| `chat --guild_id G --channel_id C --message "..."` | Preview a reply (not stored) |
| `imports preview` · `imports start` | Import conversations (CSV and raw archives up to 1 GiB per file; see [Memory blocks](https://github.com/kim0040/masamong2/wiki/Memory-Blocks#size-limits-and-interruptions)) |
| `memory blocks list/show/prepare/update/delete` | Memory blocks |
| `memory reindex [--dry_run true] [--budget_usd 0.5]` | Indexing |
| `memory summaries rewrite [--dry_run false] [--budget_usd 1.00]` | Write summaries again that were cut off before v1.14. Only counts and estimates unless `--dry_run false` |
| `memory search --guild_id G --channel_id C --query "..."` | Memory search (evidence and scores) |
| `memory backfill [--guild_id G --channel_id C]` · `memory backfill --status true` | Fill in Discord messages missed while off (last `memory.backfill_days` days) |
| `memory changes retry` | Try again now what the database refused: edits, deletions and new messages (see below) |
| `summaries --guild_id G --channel_id C [--refresh true] [--saved true]` | Channel summary (folds in only new messages; `--saved` shows the last one without a model call) |
| `events --guild_id G --channel_id C [--query "..."]` | Timeline of events (by date; with a question, only related ones) |
| `messages search --rooms R --query "..."` | Original-text search (free) |
| `memory review` · `memory reviews` | Correct or exclude evidence |
| `people list` · `people merge` | Merge a person's names |
| `turns list` · `turns get --id T` | Conversation records |
| `trace show --id T` | A turn's diagnostic trace |
| `eval run` · `eval runs` | Search quality evaluation |

**`memory changes retry`**: an edit or a deletion of a message that the database refused, and a new message it could not store, wait as files. They are tried again by themselves after 1, 5 and 30 minutes and then every hour, and all at once when Masamong starts. While an edit or a deletion waits, the bot stays silent in the rooms of that message, so that it does not repeat words that are gone. `masamong doctor` (`waiting_changes`), the console's Home and a message to the operators tell you about it. Fix the cause first (a full disk or a damaged index, for example; the log says which), then use this command instead of waiting for the next try. It answers within 20 seconds how many were applied (`applied`) and how many still wait (`waiting`). **Try again now** under **Logs & diagnostics → Health check** does the same.

## Tools

| Command | What it does |
|---|---|
| `tools list` | Tool state and today's usage |
| `tools configure --id ID ...` | On/off, limits, command words, defaults |
| `tools test --id ID [--input JSON \| --input-file F]` | Test run |
| `weather`, `disasters`, `finance quote`, `finance fx`, `search` | Run a tool directly |
| `places search --query "..." [--size 5]` | Look up places (Kakao Map; needs a Kakao key, otherwise it answers that it is not configured) |
| `activity ranking --scope discord:<channel ID> [--period today\|week\|month\|all]` | Top talkers of a channel (message counts only; `--scope` names the channel, the default period is `week`) |
| `read --url https://... [--max_chars 2800]` | Read one public web page as text (link reading; off until turned on under **Tools**, and it sends the address to Jina Reader) |
| `polls create/vote/close/result` | Polls |
| `images --prompt "..."` | Generate a picture (the `image` model role) |
| `fortune` · `transfer-notices` · `notices status` | Fortune, transfer notices, school notices |
| `notices subscribe --op collect` | Collect notice boards now (`--op list`: subscribers; `--op pause/resume/delete --user_id U --kind school`) |

## People and consent

| Command | What it does |
|---|---|
| `users` | Each person's consents, subscriptions, settings, blocks (birth data and notice profiles are not shown) |
| `privacy` · `privacy --user_id U --scope memory --decision withdraw` | View or withdraw consent (only the person can give consent, in Discord) |
| `preferences --user_id U [--timezone Asia/Seoul] [--reset true]` | Personal settings |
| `fortune subscribe --op unsubscribe/delete --user_id U` | Stop a fortune subscription or delete fortune data |
| `access [--operators '["ID"]'] [--blocked_users '["ID"]'] [--guild_admins false]` | Operators, block list, server managers' admin command |
| `reminders --op list [--guild_id G] [--channel_id C] [--user_id U] [--status S]` · `reminders --op cancel --id R` · `reminders --op pause\|resume --id R` | List or cancel reminders, pause or resume a repeating one (people set and change their own in Discord) |
| `participation --guild_id G --channel_id C [--mode off\|shadow\|conservative]` | Chiming-in mode and decision log (`--review ID --verdict good\|bad` to review) |

## Providers, models and costs

| Command | What it does |
|---|---|
| `providers list` · `providers test` | Provider state and connection test |
| `models list` · `models select` · `models embed-width` | Models, embedding width (same model: 1024, 2048, 0 = full width) |
| `usage` · `usage period` · `usage models` | Monthly budget and usage, totals for a period, cost and state of each model by job |
| `stats query` · `stats series` · `stats weekly` · `stats quality` · `dashboard` | Statistics |
| `stats export [--from DATE] [--to DATE] --file PATH [--reset-id]` | Write the weekly statistics file to share by hand (see [Statistics](https://github.com/kim0040/masamong2/wiki/Statistics)); nothing is sent |

## Operations

| Command | What it does |
|---|---|
| `jobs list/get/watch/cancel/retry` | Background jobs |
| `backup create/list/verify/restore/delete` | Backups |
| `schedules list` · `schedules run` | Scheduled tasks |
| `storage status` | Storage: location, rows per table, disk use and free space; `--counts false` skips the rows (SQLite; `storage migrate` was disabled with TiDB) |
| `migration apply --path V1.db [--confirm true]` | Import the previous bot's personal settings (plan, then import) |
| `audit` | Audit log |
| `alerts status` · `alerts test` | Operator alerts (Discord DM): status and a test |
| `serverlog test --guild_id G` | Post a test entry to a server's log channel (`channels list` shows each server's `log`) |
| `updates status` · `updates check` | Update check result, and check now |
| `runtime history` | Uptime history (starts, stops, restarts, crashes and why) |
| `locales` | Languages |

## Recovery commands (`masamongd`)

You normally never run `masamongd` yourself. If a restore, a reset or a program update could not finish, the daemon keeps running without opening the database and serves a localized recovery page instead of the bot ([Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting#the-console-shows-recovery-required-maintenance-mode)). `masamong open` and the tray's **Open** command reach that page. It lists only the recovery commands that work for the current state. `status` and `doctor` only read; `retry`, `rollback`, `cancel` and `abandon-update` need the data folder to themselves, so stop the maintenance daemon with `masamong stop` first.

| Command | What it does |
|---|---|
| `masamongd --version` (or `version`) | Print the version as JSON; opens no data folder |
| `masamongd --help` (or `help`) | List the options; opens no data folder. A word or an option it does not know starts nothing and ends with exit code 2 |
| `masamongd --data-root DIR --maintenance status` (or `doctor`) | Show what is pending without opening the database: `maintenance`, `case`, `operation` (`restore`, `reset` or `update`), `phase`, `completed_targets`, `recovery_commands` (only commands valid for this state), `recovery_requires_stopped_daemon`, and `bot_running` / `schedulers_running` (both false) |
| `masamongd --data-root DIR --maintenance retry` | Resume the interrupted operation where it stopped |
| `masamongd --data-root DIR --maintenance rollback` | Put the previous state back: a restore's database, WAL and settings, or a program update's old pair of programs |
| `masamongd --data-root DIR --maintenance cancel` | Cancel an operation that has not touched live files. An unreadable or old-format marker is moved aside as `maintenance-refused-*.json` only when no recovery files show that data was already moved |
| `masamongd --data-root DIR --maintenance abandon-update [--yes]` | For a stuck program-update journal after reinstalling: keep all program files and move only the journal to `.masamong-update.abandoned-<time>.json`. Without `--yes`, type `abandon` when prompted; the kept old and staged files remain until that record is removed |

A **reset** cannot be rolled back or cancelled once it has started erasing; finish it with `retry`. The backup taken before the reset (kind *Before reset*) is how you get the data back afterwards. Run only the command listed by the recovery page. A restore that fails before any live file is moved clears its staged copies, records the failure and keeps the bot running. A committed restore is successful even if a locked old file cannot be deleted yet; cleanup is retried at startup and hourly, and doctor lists what remains.

```powershell
# Windows: the programs are in %LOCALAPPDATA%\Programs\Masamong, which is on your user PATH
masamong stop
masamongd --data-root "$env:APPDATA\Masamong" --maintenance status
masamongd --data-root "$env:APPDATA\Masamong" --maintenance retry
masamong start
```

## Automation examples

```bash
# Save usage as JSON every day
masamong usage --output json > usage-$(date +%F).json

# Pause and resume replies around maintenance
masamong runtime pause
masamong runtime pause --paused false

# Make sure it is running (in a script)
masamong status --output json | grep -q '"running":true' || masamong start
```

```powershell
# The same in PowerShell
masamong usage --output json | Set-Content -Encoding utf8 "usage-$(Get-Date -Format yyyy-MM-dd).json"

masamong runtime pause
masamong runtime pause --paused false

if (-not (masamong status --output json | ConvertFrom-Json).output.running) { masamong start }
```
