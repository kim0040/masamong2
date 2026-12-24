# Admin console

[한국어](https://github.com/kim0040/masamong2/wiki/관리-콘솔) | **English**

The admin console is a web interface built into the `masamongd` service. Day-to-day monitoring and settings happen in the console; the command line is for scripts and emergency recovery. Everything the console does can also be done from the CLI ([CLI commands](https://github.com/kim0040/masamong2/wiki/CLI-Commands)).

## Opening it

| Where | How | What it does |
|---|---|---|
| This computer | The Start menu (Windows), the applications menu (Linux) or **Masamong** in the Applications folder of your home folder (Mac); the icon next to the clock or in the menu bar | Starts the bot if it is stopped and opens the console in your browser, signed in |
| This computer, in a terminal | `masamong open` | The same |
| A remote server | `masamong connect user@server`, typed on your own computer | Opens an SSH tunnel to the server and the console through it |
| Your Tailscale devices | `http://<tailnet name>:<port>/` | `tailscale serve` on the server connects the console to your tailnet; allow that name on Display & access (below) |
| Light / text-only | `http://127.0.0.1:<port>/lite` | A page without JavaScript: what needs attention, the state of Discord and the chat model, pause and restart, in all five console languages. Signing in there is a form that sends the token in the request body, not in the address, and the page shows the command for this system and where the token file is |
| Desktop tray | `masamong tray` | Puts the icon in the menu bar (macOS) or notification area (Windows, Linux) |

The console only listens to the computer it runs on (`127.0.0.1`). No port is opened to the outside, and you sign in through the one-time links that `open` and `connect` make. There are no passwords or user accounts to manage.

On Windows, the commands the console shows you (sign in again, sign out, "the service is stopped") are written for the shell you are likely in: PowerShell as `& "C:\...\masamong.exe" open` with a `cmd.exe` form beside it when it differs. The login page prints the home folder as `$env:USERPROFILE` / `%USERPROFILE%`, not your account's real path.

### Start with the computer

The bot is off after a restart of the computer unless it starts by itself. Turn on **Start when I log in** under **Maintenance** (on a server without a screen the switch is called **Start with the server**; the last page of the first setup has it too), tick **Start at login** in the icon's menu, or run `masamong autostart on`. On a Linux server this also keeps the bot running after you log out. Where only an administrator may allow that, the Maintenance page shows the command to run once on the server.

### Opening the console of a remote server (start here)

Even when Masamong runs on a server without a screen (a VPS, a box at home), you open the console in **your own computer's browser**. Nothing on the server has to be opened in the firewall. The SSH login you already use carries an encrypted passage (an SSH tunnel) between your computer and the server, and the console comes through it.

**What you need**

- From a terminal on your computer, `ssh user@server` logs you in to the server. macOS, Linux and Windows 10 or later come with `ssh` (on Windows, run it in PowerShell; if it does not know `ssh`, add **OpenSSH Client** under Settings > Apps > Optional features).
- Masamong installed on your computer too, with the setup page left out: on a Mac or Linux `curl -fsSL https://raw.githubusercontent.com/kim0040/masamong2/main/install.sh | sh -s -- --no-open`; on Windows run `$env:MASAMONG_NO_BROWSER = '1'`, then the usual install line, and open PowerShell again ([Installation](https://github.com/kim0040/masamong2/wiki/Installation#on-your-own-computer)). If you cannot install it there, see [Opening it with ssh alone](#opening-it-with-ssh-alone) below.

**Step 1: check the SSH login**

```bash
ssh user@server          # you should reach the server's prompt without a password, or after typing one once
exit
```

`user` is your user name on the server and `server` its address (IP or domain). The first time you connect, ssh asks `Are you sure you want to continue connecting (yes/no)?`. If it is your server, type `yes`.

**Step 2: connect from your computer**

```bash
masamong connect user@server
```

On a Mac or Linux, in the window you installed Masamong in, type `~/.local/bin/masamong connect user@server`.

The terminal then shows, one after another:

1. `asking user@server to start masamong…`: if Masamong is stopped on the server, this starts it. SSH may ask for your password or key passphrase.
2. `Connecting once more for the console. SSH may ask for your password again.` After you type it, Masamong waits up to about 100 seconds for the console.
3. `opened the console at http://127.0.0.1:<port> — press Ctrl+C to close the tunnel (the bot keeps running)`. Your browser shows the console, **already signed in**.

**Step 3: close it when you are done**

Press `Ctrl+C` in the terminal or close the terminal window. Only the tunnel closes; **the bot keeps running on the server.** Next time, step 2 is all you need.

**Common cases**

- **The same address every time**: `masamong connect user@server --port 8787` always opens `http://127.0.0.1:8787`, so you can bookmark it.
- **You log in with a key file or to another SSH port** (as in `ssh -i ~/.ssh/mykey -p 2222 user@server`): write the same after `connect`.

  ```bash
  masamong connect -i ~/.ssh/mykey -p 2222 user@server
  ```

  A nickname from `~/.ssh/config` works too: `masamong connect my-server`.

- **Masamong is installed somewhere else on the server**: pass its path, e.g. `--remote_command /opt/masamong/bin/masamong`.
- **The server uses another data folder**: pass it, e.g. `--remote_data_root /srv/masamong`.

### How `connect` works

1. It logs in to the server over SSH and runs `masamong open --no-browser` there (starting the service if needed).
2. The server returns a one-time sign-in link.
3. A free port on your computer is forwarded to the server's console port (`ssh -L`).
4. The link opens in your browser. `Ctrl+C` in the terminal closes the tunnel.

| Option | Meaning |
|---|---|
| `-i ~/.ssh/mykey` | Key file for the SSH login, as with `ssh` (the long form is `--ssh_key`) |
| `-p 2222` | SSH port of the server, as with `ssh` (`--ssh_port`) |
| `--port 9000` | Port of the console on your computer (default: any free port) |
| `--remote_data_root /srv/masamong` | The server's data folder |
| `--remote_command /opt/masamong/bin/masamong` | Path of `masamong` on the server (by default `~/.local/bin` and `/usr/local/bin` are searched first, then the server's PATH) |

`connect` runs your computer's own `ssh`, so everything in `~/.ssh/config` (key files, ports, jump hosts) applies. With SSH key login on the server, you can manage it without opening the console port in the firewall.

### Opening it with ssh alone

When you cannot install Masamong on your computer (a work laptop, say), one `ssh` command makes the tunnel.

1. **Find the server's console port**: on the server, run `masamong status --output json` and look at `"bind"`. The default is `127.0.0.1:8787`, which the example below uses.
2. **Open the tunnel from your computer**:

   ```bash
   ssh -N -L 8787:127.0.0.1:8787 user@server
   ```

   The first `8787` is the port on your computer; `127.0.0.1:8787` after it is the console's address inside the server (the `bind` from step 1). `-N` means "no command, tunnel only", so **it prints nothing and just waits. That is normal.** Leave that window open. With a key file, add it: `ssh -i ~/.ssh/mykey -N -L …`.
3. **Open it in the browser**: go to `http://127.0.0.1:8787`. On the sign-in screen, paste the value that `masamong admin token` prints on the server.
4. **Close it**: `Ctrl+C` in the tunnel window. The bot keeps running on the server.

If port 8787 is already taken on your computer, ssh says `bind [127.0.0.1]:8787: Address already in use`. Change only the first number (`-L 9000:127.0.0.1:8787`) and open `http://127.0.0.1:9000`.

### When the remote connection fails

`masamong connect` starts its own messages with "masamong connect:". What ssh says itself stands above them. The terminal speaks the language of your computer (see [CLI commands](https://github.com/kim0040/masamong2/wiki/CLI-Commands#common-options)); the sentences below are the English ones.

| What the terminal says | Cause and fix |
|---|---|
| `SSH is not installed here.` | Install OpenSSH and run the command again. On Windows: Settings > Apps > Optional features > OpenSSH Client |
| `Permission denied (publickey)`, or the password prompt keeps coming back | The SSH login itself fails. Check that `ssh user@server` works on its own; with a separate key file, add `-i <key file>` |
| `Connection timed out`, `Could not resolve hostname` | Wrong server address or SSH port, or the server is unreachable. Check the address; for another SSH port, add `-p <port>` |
| `The SSH connection to user@server did not work (the reason is above).` | ssh could not log in; read the line above it, such as one of the two rows before this one |
| `Masamong was not found on user@server. Install it there first: …` | Install it on the server. If it is installed somewhere else, find it there with `which masamong` and pass `--remote_command <path>` |
| `remote open failed: exit status …` | Masamong on the server could not open its console; the reason is printed above. On the server, run `masamong status` and `masamong doctor` |
| `unexpected reply from remote masamong` | A shell startup file on the server (`.bashrc` and the like) may print a greeting that gets mixed into the reply. Make it print nothing in non-interactive shells, or use the ssh-only way above |
| `The SSH connection for the console was not made (the reason is above). Run the same command again.` | The tunnel failed. Run the command again |
| `Port 8787 is already in use on this computer, perhaps by a Masamong that runs here. …` | Choose another number after `--port`, or leave `--port` out |
| `The console on user@server did not answer in time. …` | If SSH was still asking for your password, run the command again. Otherwise check the server with `masamong status` and `masamong doctor` |
| `The connection to user@server has ended. The bot keeps running there. Run the same command again to open the console.` | The SSH connection dropped. Run the command again |
| `No browser could be opened here. Open this address yourself (it signs you in and works for 2 minutes): …` | Copy the address into a browser on the same computer |

### Through a Tailscale name

When the server and your device are on the same Tailscale network (tailnet), one address opens the console without SSH. The console still listens on `127.0.0.1` only; `tailscale serve` on the server forwards requests for the tailnet name to it.

1. On **Display & access → How to get in**, click **Allow this name** next to this computer's detected Tailscale name. The name goes into `admin.web.hosts`.
2. Run the command shown on the same card once in the server's terminal: `tailscale serve --bg --http=8787 http://127.0.0.1:8787` (the console port).
3. On a device in the tailnet, open `http://<name>:8787/` and sign in once with the access token (`masamong admin token`).

Requests for any name not in `admin.web.hosts` are refused (DNS rebinding). `tailscale serve` is tailnet-only; do not use `tailscale funnel`, which publishes to the internet. To turn it off, run `tailscale serve --http=8787 off` and remove the name.

### Issuing a new access token

If the access token or a link that carries it may have leaked, issue a new one: **Display & access → How to get in → If you opened the browser yourself → Issue a new token**, or `masamong admin token rotate` on the server. The old token, links that carry it, unused one-time links and every sign-in stop working at once. The console window that asked stays signed in; other browsers and devices sign in again with the new token (`masamong admin token` prints it). The tray icon and `masamong` commands read the new token by themselves.

## Pages

| Home | Room settings |
|---|---|
| ![Home](https://github.com/kim0040/masamong2/raw/main/docs/images/readme/en/home.png) | ![Room settings](https://github.com/kim0040/masamong2/raw/main/docs/images/readme/en/room.png) |
| **Tools** | **Memory** |
| ![Tools](https://github.com/kim0040/masamong2/raw/main/docs/images/readme/en/tools.png) | ![Memory](https://github.com/kim0040/masamong2/raw/main/docs/images/readme/en/memory.png) |

(All screenshots are from practice mode.)

The left menu has 14 entries (Operate 3 · Bot 4 · Memory 3 · Insight 1 · System 3). Pages used together share one entry with tabs on top: **Stats & costs** (Statistics | Costs & limits) and **Maintenance** (Service & backups | Settings file & history). **Display & access** is at the bottom of the menu and in the top bar. Addresses did not change, so old bookmarks (`/usage`, `/settings`, `/display`) still open.

The **?** button next to each page title shows that page's guide. Only the home page shows its guide on its own the first time.

| Path | Menu | What it is for |
|---|---|---|
| `/` | Home | Health checks, the setup checklist, this month's API spend, notifications, recent conversations |
| `/turns` | Conversations | Each turn's reasoning (intent, tool calls, memory evidence, reply, latency, cost), and why a message was not answered (limit, budget, pause, …). Reactions people put on a reply in Discord and **Rate this reply** show as 👍/👎 (with the reasons given for bad). Signals detected from what people did after a reply (called again, thanks, laugh, correction, tagging again after a skipped message, declining a thread offer) show apart as a dashed "Detected (hint only)" chip and are not part of the rating totals. **Your marks**: "Was this reply right?" in a turn's detail stores `Right`, `Wrong` or `Out of date` apart from people's ratings (one per turn, no reason field), with totals by period, by kind of answer and by tool above the list. A number there leads to its conversations; the first filter also finds conversations worth a look (corrections, tags after a skipped message, bad ratings, errors), answers that stated something nobody looked up, slow answers, and each reaction or mark. "Draw 30 at random" takes answers not marked yet, of the kind you choose (web search, memory, not looked up), to mark one after another. The detail draws the steps of a reply as bars at the times they really ran, and a piece of memory used for the answer can be corrected or left out of the search right there. New conversations come in by themselves only while the top of the list is in view; while you read, they wait behind a button. A turn whose content is gone (message deleted, memory consent withdrawn, retention period passed, or a room that keeps no text) cannot be marked. A mark never changes how the bot behaves |
| `/jobs` | Jobs | Background jobs (memory indexing, CSV analysis, migration): progress, time left, cancel and retry |
| `/rooms` | Servers & rooms | The **Servers** card: approve a newly invited server, decline and leave it, or revoke the approval, and see who is blocked in it. Each server's **Server log** picks its log channel (off at first; automatic = a channel named `logs`), what goes there (deleted messages, problems) and sends a test entry. Pick each room's persona in the list, switch replies on or off per room, or tick several rooms and use the bar at the bottom of the screen to turn them on or off, or change reply mode and persona, all at once. Each room has its own workspace: **Replies & persona** (reply mode, persona, rules, try before saving; chiming in off / record only / speak up, with its decision history), **Memory** (collect and search switches, attached blocks, channel summary, catching up missed messages, timeline), tools and access, copying settings to other rooms. **Why no answer?** names what keeps the bot silent in the room and links to where it is changed. In practice mode the sample room shows as "Practice server · practice channel" |
| `/tools` | Tools | Built-in and custom HTTP tools: on/off, limits, test runs, usage. Notice collection status and refresh; morning fortune delivery status. The server shows whether each tool can answer right now (no key, needs a model, memory needs indexing, nothing to remember yet, unavailable in practice mode). **Read a link** sends links to an outside service (Jina Reader), so it must be turned on explicitly, with a dialog that explains what leaves. The page also holds the **"still looking" line** setting (`chat.progress`: deep searches only, also when slow, or off), and the `search.web` tool page has a **Reading the pages** card (pages per search, pages for a deep search, page reader, daily cap; [Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits#web-search-depth-pages-and-cost)). Earthquake and warning posts are switched under **Disaster alerts → Operations** (all, warnings, marine, magnitude thresholds), where a leftover `warning_regions` value can be cleared. Set the room’s alert switch and regional watch levels on its Replies tab, which also shows whether each saved area matches one seen in KMA warnings |
| `/persona` | Persona & language | Create personas (from an example; the ID comes from the name, a readable one even for a name without Latin letters, and it stays editable) and edit them, **apply to rooms** (many at once, different per room), see where each is used, try before saving. Choices are grouped by language, the room's language first. The list follows the console/system language automatically (a per-admin manual choice is remembered); built-in personas can be hidden and restored. The default for a room with none is marked: `warm_ko` / `warm_ja` when **New rooms start polite** is on, otherwise the casual preset |
| `/people` | People & access | People seen in stored Discord messages by server (names, message counts, first/last seen, active memory counts; no message text), linked to their consent/settings record when one exists; each person's consents, subscriptions (fortune, notices) and settings; **what the bot remembers about a person in a server** (open a person → **What the bot remembers**: each line with its kind, whether the person said it themselves or others said it and who, and its date; hide single lines, or forget everything after a preview; no free-text input); withdraw consent and delete personal data; operators and block lists; **DM conversation** (who may chat, per-person and all-DM daily limits, today's use); **operator alerts** (Discord DM on/off, severity, test, last result) |
| `/blocks` | Memory blocks | Upload chat CSV, estimate time and cost, index in the background, block details, attach to rooms, indexing schedule |
| `/lab` | Answer lab | Compare search modes (keyword, meaning, rerank), test conversations, check search quality. The expected cost, an average of the last 60 days, is shown before you run something, and nothing starts when the month's budget has too little left. A full reply really searches the web |
| `/memory` | Memory | Meaning and keyword search, timeline of events, evidence review, correct or exclude memories, merge people by hand. The **People memory** tab is the paid backfill for what people said about each other (operators only, see below) |
| `/stats` | Stats & costs › Stats | Daily usage, reply latency, cost by kind. **Use by week** shows up to 12 weeks of calls by members, how many people called, all messages and the reply length (the Activity tab of a room shows that room alone). The **Quality** tab compares waiting times, reactions, your marks and what the answers rested on with the same number of days before. The **Export statistics** card builds a weekly file to share by hand ([Statistics](https://github.com/kim0040/masamong2/wiki/Statistics)) |
| `/usage` | Stats & costs › Costs & limits | Monthly budget and daily tool limits. **Models by job** shows which model did which job in the chosen period: cost, calls, input read from the cache, time, failures and answers cut at the length limit. **Reset this month's spend** starts the budget count from now; it can be undone this month, while daily history and provider usage or key limits stay unchanged. The count resets automatically next month. A **limit preset** (relaxed, normal, strict) fills every tool's per-person and per-room limits and cooldowns at once (overall daily limits stay), and nothing changes until you save. Tools used today, tools with limits and paid tools come first |
| `/connections` | Connections | Starts with a summary row (whether models, Discord and search & data work now, with the one button that fixes what is blocked), then models → Discord → search & data services. Roles stopped by a missing key are listed in one line above the table, and a price is changed by clicking its cell. Models per role (reply, planner, summary, embedding, rerank, image), token prices, key status, Discord and outside services. A saved key is tried at once with a free request, and a rejected one shows "key rejected" on the card (the wizard's model step does the same). Optional services without keys (search, data) are listed on one line instead of cards. **Fill roles** has a checkbox per role; if memory is already indexed, the embedding model is left out by default and checking it shows how much would be re-indexed and what it would cost (re-indexing can start right after). Reference prices older than four months are flagged for a re-check. Input the host served from its prompt cache is priced at the cache price: from the model list API first (OpenRouter `input_cache_read`), then the published price, and it can be entered by hand in the price dialog (optional). The Discord card checks the bot's name, ID and message-reading permission with Discord using the saved token |
| `/settings` | Maintenance › Settings file & history | The full settings form (a fitting input for every value: switches, choices, times, weekdays, time zones, amounts; the default shown when a field is empty; person aliases edited row by row. Items with their own page — Discord, models, budget, memory, tools, servers, personas, access, alerts, backup — show a button to that page first, and the values appear after "Edit here"), YAML import and export, revision history, named snapshots and rollback |
| `/logs` | Logs & diagnostics | Live log (the service's real log, last 3,000 lines), health checks (`doctor`; edits and deletions of messages that did not reach the database can be tried again here), uptime history, trace lookup. Follows the light/dark theme. Viewing logs does not itself create log or history entries |
| `/maintenance` | Maintenance › Service & backups | Create and verify backups, one-click restore, SQLite integrity check, migration from the previous bot, restart, start at login, update check (with what the newer release changes, when it carries release notes) and update from the console, a What's new card with the running version's notes (operator notes included), reset (a warning and a typed word; a backup first by default) |
| `/display` | Display & access | Theme (light, dark, system), language, density, reduced motion, how to connect (this computer, SSH command, manual tunnel), reset the guides |

## Person memory and the paid backfill

**Person memory** is a collection of lines, one per thing someone said about someone (setting `memory.people`, on by default). When the bot answers it looks at the lines about the person who spoke to it and the people who came up. What someone said about themselves is used anywhere in the server; what others said is used with their name ("said by Chris") and only in the channel group it came from.

- **Seeing one person's memory:** **People & access** → open a person → **What the bot remembers**. Pick a server and the lines about that person appear with their kind (nickname, like, dislike, trait, status, appearance, relation, other), whether the person said it or others did, who said it and the date. The summary at the top counts their own words, what others said and "remember this" entries. **Hide** on a line asks for confirmation, after which the line is no longer used or made again. **Forget this server's memory** shows a preview (with the person-memory count) first. There is no field for typing a memory in.
- **Paid backfill (operators only):** the **People memory** tab of **Memory**. It pulls person memory out of Discord history that already exists. It calls a model, so it costs money, and it runs **only when an operator presses each step**; an update or a restart never starts it. It needs an Anthropic provider (`api.anthropic.com`) in the settings and never rebuilds existing summaries or embeddings.
  1. **Estimate cost:** choose a server and a limit (3 dollars by default); no model is called, and you see rooms, windows, lines, the cost range per model and whether it fits the limit.
  2. **Pilot:** 60 windows go once to Haiku 5.5 and once to Sonnet 5.5. Nothing is saved. A table per model (rejected, refused, cost) and **View pilot results** (lines tied by name only, lines the two models read differently, a sample of what others said) show the quality.
  3. **Run:** pick a model (Haiku by default, Sonnet if Haiku falls short) and the rest goes through Message Batches, with progress (windows, money spent against the limit, why it stopped). It stops at the limit and can be continued.
  The limit is one total per server for pilot and run together (6 dollars at most). The rules are in the [operations guide](https://github.com/kim0040/masamong2/blob/main/docs/memory-operations.md) (Korean).

## Conveniences

- Light, dark and system themes, three density levels, Korean, English, Japanese, Simplified Chinese and Spanish interface (more languages are picked up automatically)
- A command palette (`Cmd+K` / `Ctrl+K`; it finds rooms by their name or their server's), a notification center, and **Pause all** (stop replies in every room)
- Live updates over server-sent events, an unsaved-changes bar, confirmation dialogs for destructive actions
- Layouts for phones (drawer menu), tablets and desktops. On a phone the menu is a real dialog: while it is open the page behind it is inert, Tab stays inside it, `Esc` or a tap outside closes it, and focus returns to the menu button. A table wider than the screen scrolls sideways and shows a soft edge on the side that has more
- **When something does not load**: a page or card that cannot load shows a card with the reason and a **Retry** button instead of an endless skeleton, and after 3 seconds a "still loading" line. If a refresh fails while data is showing, one strip says "some data could not be refreshed" with Retry. A request that cannot reach the service (network down) never leaves a button spinning or throws away what you typed.
- **Dialogs and forms**: Enter in a text field runs the dialog's main button (not while a Korean, Japanese or Chinese IME is composing); a click outside a dialog you have typed into does not close it; leaving a page with unsaved changes asks in the console's own dialog; wrong values (a room ID, a budget amount) are flagged next to the field while you type. The browser tab title is the page name (`Rooms · Masamong`).
- **Browser history and unsaved edits**: Back and Forward use the same guard as console links. If you choose to stay, the current page and address are restored. Closing or reloading the tab while a draft is dirty opens the browser's unsaved-changes prompt.
- Scrolling down slides the top bar away to give the page the whole screen; scrolling up a little brings it back (it always shows near the top of the page, while keyboard focus is in it, and while the menu or search is open). The left menu and side panels move up with it.
- **Stop and restart**: after a stop (console button, `masamong stop` or the menu bar icon), the console switches to a "service stopped" screen with the command to start it again, and reloads by itself when the service is back. During a restart it shows "restarting" instead of a connection warning. The change history records where the stop or restart came from (console, CLI, menu bar icon).
- **Sign out**: the dialog first shows how to get back in (the `open` and `admin token` commands for this install, in PowerShell and `cmd.exe` form on Windows); the sign-in page shows the same with copy buttons. Since the console only opens on this computer or through an SSH tunnel, closing the window is enough.
- **Practice mode**: a sample environment fully separate from the real database, with no outside calls and no costs. Sample data exists only there: the first lines of the log (`example=practice`) and a month of uptime history are examples; in normal mode logs, history and health checks are the real service's. What you do in practice mode is logged only in the practice log.

## Revisions and rollback

Every change made from the console, the CLI or Discord admin commands is recorded as a **revision**.

- **Change history**: who (console or Discord name), from where (console, Discord, CLI, automatic), in which server, and a before/after diff. Filter by source, result or text, load older entries, export as CSV. Calls that change nothing (lists, status) are not recorded.
- **Rollback**: return to any earlier revision (`masamong config rollback --revision N`).
- **Snapshots**: save a known-good configuration under a name and restore it at once.
- Concurrent edits are serialized, and saving over a stale view is detected as a conflict instead of overwriting. The Settings form saves against the revision its draft started from: if the settings changed elsewhere in the meantime you get the conflict message and the draft is rebased on the newest settings with your edits on top.

Most changes apply immediately without a restart. Changes that need one (such as a new Discord token) say so in the console.
