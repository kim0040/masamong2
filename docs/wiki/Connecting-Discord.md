# Connecting Discord

[한국어](https://github.com/kim0040/masamong2/wiki/Discord-연결) | **English**

The bot on Discord is your own: you make it on Discord's site, give its token (a long password for the bot) to Masamong and invite it to your server. The setup page in the console takes you through the same steps.

## 1. Make the bot

**[Open the Developer Portal](https://discord.com/developers/applications)**

1. Sign in, press **New Application**, type a name (it becomes the bot's name) and press **Create**. You see the page of your new application.
2. Choose **Bot** on the left. Under **Privileged Gateway Intents**, turn on **Message Content Intent** and press **Save Changes**. Leave the other two off.
3. On the same page press **Reset Token**, then **Yes, do it!** Discord may ask for your password or a 6-digit code. Press **Copy**.
4. Paste the token on the **Discord** step of the setup page (later: **Connections → Discord**) and press **Save and enable**. The page says that it found your bot.
5. If **Restart now** is offered, press it. On a first setup the service restarts by itself. The page then says that the bot is online on Discord.
6. Press **Open the invite in Discord**, pick your server, then **Continue** and **Authorize**. Only servers that you own or may manage (the Manage Server permission) are listed. The bot is now in your server.

Three things people stumble over:

- There is no "create bot" button to look for. A new application already has its bot.
- After you turn the switch on, press **Save Changes**, or it stays off.
- The token is shown only once. Tell it to nobody. If you lost it, press **Reset Token** again and paste the new one.

**What Message Content Intent is for.** With it the bot reads the conversation, remembers it and hears its name. Without it (the switch in the portal off, or the setting `discord.message_content` off) it answers only @mentions, replies that ping it, direct messages and slash commands, and it remembers no conversation. The setup page turns the setting on by itself when the switch in the portal is on.

**What the console does with the token.** You do not need to copy the application ID: when the token is saved, the console asks Discord itself (`GET /applications/@me`, `masamong discord check`), fills in the bot's name and ID (`instance.expected_bot_id`) and shows whether **Message Content Intent** is on in the portal. If Masamong is set to read messages while the portal has the intent off, Discord refuses the connection (close code 4014) and the console says so, with a link to the portal. A rejected token gets the advice to press **Reset Token**; on the setup page it does not switch Discord on. The connection keeps the settings it started with, so after a new token or a changed Discord setting the console says that a restart is needed and offers a button for it. The token is kept in the macOS Keychain or Windows Credential Manager, or in a file in the data folder that only your user can read on Linux and FreeBSD (protected by permissions, not encrypted); the settings file only holds a reference to it such as `keychain:`, `file:` or `env:` ([Security and privacy](https://github.com/kim0040/masamong2/wiki/Security-and-Privacy)).

If the bot does not come online, see [Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting#details-the-connection-to-discord).

## 2. Invite it to your server

The invite link is on the setup page's Discord step, under **Connections**, and on each room's page (**Servers & rooms → the room → Access**). You can open it for a server that you own or may manage (Manage Server). It asks only for the permissions the bot uses, never Administrator. A link made from a room page has that server preselected, which helps when you give permissions again.

| Permission | | Why |
|---|---|---|
| View Channel | required | See the channel and receive messages |
| Send Messages | required | Replies and notices |
| Embed Links | required | Tool result cards |
| Read Message History | required | Replies and surrounding context |
| Attach Files | recommended | Posting generated pictures |
| Create Polls | recommended | `/poll` |
| Add Reactions | recommended | Answering with an emoji instead of words |
| Create Public Threads | recommended | Opening a thread for a long talk |
| Send Messages in Threads | recommended | Answering inside threads |

Without a required permission the bot cannot answer in that room; without a recommended one only that feature stops. If a role or channel setting takes a required permission away, a warning appears on the home page, and **Servers & rooms → the room → Access** lists what is missing (`masamong channels permissions --guild_id <server ID> --channel_id <channel ID>`). A bot invited with an older link gets a permission that was added since when you open a new link.

### Server approval

So that nobody can put the bot into an unknown server behind your back, a server that the bot is newly invited to **waits for approval** (`access.server_approval`, on by default; the console calls it **New servers need approval**).

- Saving a room approves its server, so the server you set up first needs nothing more. For a server added later, press **Approve** at that server under **Servers & rooms**.
- In a waiting server the bot stores nothing, watches nothing and answers nothing. Slash commands get a "waiting for approval" notice; `!` commands are ignored silently. Withdrawing privacy consent, seeing and deleting what the bot remembers about you (`/mymemory`, `/forgetme`) and commands from bot operators (`access.operators`) still work.
- You can also **Decline and leave** (the bot leaves; settings and memory stay) there or from the warning on the home page. **Revoke** puts an approved server back to waiting.
- Servers with a configured room count as approved. Servers the bot was in before this feature are approved automatically on first connection, recorded in the change history as "automatic".
- With the switch off, the bot works in every server it is invited to.

## 3. Rooms

Masamong calls a channel a room. Set each one under **Servers & rooms** (or `masamong channels configure`). A channel that you have not saved as a room answers commands only.

| Setting | Values | What it does |
|---|---|---|
| Reply mode `respond` | `mention` · `always` · `command` · `off` | When the bot replies |
| Collect `capture` | on / off | Store the room's conversation as memory (on by default; needs `memory.capture` on, which is also the default) |
| Use memory `memory_use` | `on` · `off` | Search memory when replying |
| Persona `persona_ref` | `warm_ko`, `friendly_ko`, `friendly_en`, … | Tone and **default reply language**. A room with none uses its language's default (`warm_ko` and `warm_ja` are polite; see [Languages](https://github.com/kim0040/masamong2/wiki/Languages)) |
| Extra rules `rules` | text | Additional instructions for this room only |
| Memory blocks `memory_view.blocks` | block IDs | Past-conversation blocks this room may search |
| Tools `tools` | per tool on/off | Override a tool for this room |

```bash
masamong channels configure --guild_id 123456789 --id 987654321 --respond mention --capture true --persona_ref friendly_en
```

To copy a server or channel ID: in Discord open **User Settings → Advanced** and turn on **Developer Mode**. Then right-click the server icon and choose **Copy Server ID**, or right-click the channel and choose **Copy Channel ID**.

> [!IMPORTANT]
> **Room isolation:** a room only sees its own live conversation and the memory blocks attached to it. Conversations from other rooms, servers or DMs are never mixed in.

## 4. Commands

### Slash commands

| Command | What it does |
|---|---|
| `/weather` | Current weather and forecast (KMA in Korea, Open-Meteo elsewhere) |
| `/alerts` | Weather warnings and earthquakes (automatic posts are switched in the console) |
| `/places` | Restaurants, cafes, shops (Kakao Map; needs a Kakao REST key) |
| `/ranking` | Top talkers in this room: today, this week, this month, all time |
| `/quote` | Stock quotes (needs a Finnhub key) |
| `/fx` | Exchange rates. No option: the main currencies in your home currency, the currency of your region (won in Korea, pounds for `en-GB`, dollars for a plain `en`). `currency` (a code like `USD` or a name like `yen`): its value in your home currency first, then in the main currencies ("1 USD ≈ 1,400 KRW / 150 JPY / 0.92 EUR …"). `base`: the main currencies valued in that currency ("1 USD ≈ 148 JPY"); with `currency`, those two against each other in both directions (`!fx usd eur`). `amount`: convert that sum (of `currency`, else of the base or home currency). Values use the unit people say ("100 yen ≈ 930 won", "10,000 KRW ≈ 7.2 USD") |
| `/search` | Web search (needs a key for Tavily, Linkup, Exa, Serper, Brave, TinyFish or Kakao) |
| `/poll` | A Discord poll in this room |
| `/summary` | Three-line summary and decisions of the recent conversation (rooms that collect conversation) |
| `/image` | Draw a picture from a description (needs an `image` model) |
| `/fortune`, `/fortune-register`, `/zodiac` | Today's fortune, register your birth date and time, zodiac fortunes (needs consent; the room gets a three-line summary, the detail goes to you privately) |
| `/notices`, `/notices-register`, `/transfer` | University notices, register for notices, latest transfer-admission notices (subscribing needs consent) |
| `/remind`, `/reminders` | Reminders in plain language (confirmed with a button), list and cancel |
| `/privacy` | See, give or withdraw consent for memory, fortunes, notices and chiming in |
| `/mysettings` | Your weather place, time zone, quiet hours, language; `reset` clears what you saved, all of it or one setting |
| `/mymemory`, `/forgetme` | What the bot remembers about you in this server (only you see the answer), and a preview of it with a confirm button to delete it |
| `/updates` | What changed in the version the bot runs (only the part that matters to people using it), `previous` for the version before, `subscribe` / `unsubscribe` / `status` for a private message when the bot moves to a new release |
| `/admin` | Run the bot in this room: pause and resume, reply mode, collecting, chiming in, blocking people in this server (visible to server managers only) |
| `/status` | Whether conversation, memory, weather, search and the other parts work here right now, in words (visible only to you). The bot operator and server managers get the full check instead. `!status` is posted in the room, so it is always the short form |
| `/help` | Commands available right now: registered slash commands whose tools are ready, your language's prefix commands only when Message Content Intent and a command prefix are enabled, and the "Rate this reply" menu item |

New slash commands usually appear at once; if they do not, reload Discord (Ctrl+R, on a Mac Command+R). Turning a tool off removes its slash command from Discord's menu at once.

### Prefix commands (`!`, need Message Content Intent)

The prefix words follow the bot's language. In English: `!weather Seoul`, `!alerts`, `!quote AAPL`, `!fx usd`, `!search masamong`, `!poll lunch | gimbap, ramen`, `!summary`, `!remind tomorrow 3pm meeting`, `!reminders`, `!fortune`, `!fortune-register`, `!subscribe 08:00`, `!notices`, `!transfer`, `!privacy`, `!mysettings`, `!updates`, `!admin`, `!help`. A Korean bot answers to words such as `!날씨 서울` and `!관리`. The words live in the `locales/` language files, not in code, and can be renamed per tool (`tools.<id>.aliases`).

The bot sends a refusal notice only when the person addressed it (by mention, reply or bot name). Notices use neutral wording and do not reveal budget details; at most one is sent per channel per minute, and at most one to the same person in that channel every five minutes. If a prefix or slash command times out, its final localized error card is still sent when the Discord connection is available.

### Just talking to it

In a `mention` room, call it by name ("Masamong, what's the weather in Busan tomorrow?", "what was the cafe we said we'd go to?") and the planner model works out what is being asked, uses the right tools and memory, and answers like a friend. The names it answers to are set in `instance.bot_names`. Hearing its name needs Message Content Intent; an @mention works without it.

**Split messages get one answer.** Sending "Masamong" and then "what's the weather tomorrow?" no longer buries the question.
- A message that only calls the bot ("Masamong", "@Masamong", "hey Masamong~") is not answered at once. The bot waits up to 10 seconds for the same person's next message in that channel, which needs no mention.
- A message with content waits 1.5 seconds for more fragments, then gets one answer. Rooms that answer every message (`always`) work the same way.
- Other people's messages are never mixed in, and no request is held longer than 20 seconds.

### Talking in DMs

Send the bot a DM and it answers without a mention or its name. Tools such as weather, search, reminders and fortunes work as they do in a server, and split messages get one answer as above.
- **Who can:** by default operators and members of a server the bot serves (an approved server). The console can switch this to operators only or off. Someone the bot will not talk to gets one short notice a day. `!` and slash commands keep working in DMs even when DM conversation is off.
- **Limits:** by default 30 a day per person and 100 a day for all DMs together. Change them, or remove them, in the console. Hitting a limit gets one notice a day per kind; counts reset at midnight in `i18n.timezone`. The chat reply limits and the monthly budget still apply.
- **Kept apart:** a DM never searches server or room memory, and nothing said in a DM goes into server memory. The bot keeps only the last few exchanges as the DM's own context.
- Thread offers, emoji reactions and chiming in are not used in DMs. Settings: [`dm` in the Configuration Reference](https://github.com/kim0040/masamong2/wiki/Configuration-Reference#dm).

### Server managers' `!admin` command

Server owners and members with "Manage Server" (`access.guild_admins`, allowed by default), and bot operators, can use it (`/admin`, or `!admin`; `!관리` in Korean). Results are visible only to the caller, and every change is recorded in the console's change history with **who, which server, and via Discord**.

| Command | What it does |
|---|---|
| `!admin` | This room's state (running, reply mode, memory, collecting, chiming in, blocked people in this server) |
| `!admin pause` / `!admin resume` | Pause / resume the bot in this room |
| `!admin respond mention` | Reply mode: `always`, `mention` (when called), `command`, `off` |
| `!admin memory off` | Collecting conversation on or off |
| `!admin chime shadow` | Chiming in: `off`, `shadow` (log only), `conservative` (speak). Cannot allow more than the instance setting |
| `!admin news on` / `!admin news off` | Announce a new release in this room (once, when the bot moves to it). Off by default; see [Update news](#update-news) |
| `!admin block @name` / `!admin unblock @name` | Ignore that person's messages, commands and buttons in this server only. Bots, yourself and bot operators cannot be blocked |

### Update news

When the bot moves to a new release, it can say what changed, once, and only to people who asked:

- **A room** turns it on with `!admin news on` (server managers) or the **Post update news here** switch on the room's page in the console. It is off by default. The room gets one card with what is new for the people there.
- **A person** subscribes with `/updates subscribe` (or on the console's People page) and gets the same card by private message. It respects `dm.allow`, blocked people and quiet hours, and `/updates unsubscribe` stops it. Resetting your settings does not remove the subscription.
- A first install announces nothing. A development build, a build after a tag and the practice instance never announce. If the bot jumped over several releases, one card covers them all; a release with nothing for users sends nothing.
- Each room and person is told a version at most once, even across restarts and crashes. At most 40 messages go out per minute, so a large list takes a few minutes.
- Anyone can read the notes at any time with `/updates`. The console shows them on **Maintenance** (for operators, including the operator-only notes), and the update-available card lists what the newer release changes when the release carries its notes file.

## 5. Polls

Polls made with `/poll` or in conversation ("make a poll for lunch") use Discord's native components. Even when many people press the buttons at once, every vote is counted under a single transaction lock.

## 6. How replies behave

- From the moment the bot takes up a message, Discord shows "typing…". It waits 1.5 seconds first, in case the person sends more, and answers those messages together. When only the bot's name was said, it types once it knows that the message was meant for it.
- Replies longer than Discord's 2,000-character limit are split at paragraph boundaries.
- The bot never pings people, `@everyone` or `@here`.
- When a turn is refused for a limit, budget, pause or busy room, the bot sends a **neutral, localized notice** only if the person addressed it; the notice does not disclose a budget or limit. Notices are capped at one per channel per minute and one per person in that channel every five minutes. A room with replies turned off, and a blocked person, get nothing. The reason is in the console's **Conversations** page either way.
- When a command fails validation (a bad date, a missing field), the card says so in a plain sentence in their language. A command that times out still gets a localized error card when Discord is reachable; permitted operators and server managers also see its error code. Raw technical errors and paths stay in the log.
- Replies and card posts stop as soon as the service is told to stop, so a long reply is not half-sent after a stop.
- A command whose tool has no answer (no key, nothing found) carries on as a normal conversation instead of ending on an error card ([Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting)).
- Result cards are trimmed to Discord's embed limits (title 256, body 4,096, 25 fields, 6,000 in total).
- **Feedback on replies does not clutter the chat.** The bot puts no emoji on its own replies.
  - It quietly counts only the reactions people add **themselves** to its replies. 👍 ❤️ 😂 🔥 and the like count as good, 👎 ❌ 😕 and the like as bad, and anything else is ignored.
  - Long-press or right-click a reply and choose **Apps → Rate this reply** to leave good or bad. After bad you can pick a reason (optional). Only you see that window.
  - The results show as 👍/👎 on the conversation in the console's **Conversations**. Reading reactions (Guild Message Reactions) is not a privileged intent, so there is nothing to turn on in the developer portal.
- Personal fortunes and notice briefings go by DM or a message only you can see. If DMs are blocked, nothing is posted in the room; the failure is logged.

## 7. Chiming in

The bot can step in with something useful on its own. It is off by default and needs both the global switch (`participation`) and the room's **Chiming in** option.

- **Record only (`shadow`)**: the bot decides whether it would speak and writes the sentence to the log only, so you can check its judgment in the console first.
- **Speak up (`conservative`)**: it speaks, in one or two short sentences, only when strict checks pass.
- **What it looks for**: a factual question nobody answered for a while (45 seconds by default), and plans with a clear date and time. For plans it shows a "Shall I set a reminder?" card and schedules a reminder only for whoever presses the button.
- **Filtered before any model call**: messages calling the bot directly, private back-and-forth between two people, blocked people, people who withdrew consent (`/privacy`), the cooldown (180 seconds) and frequency limits (3 per hour, 10 per day).
- If someone answers first or the conversation moves on while it waits, it stays quiet.

## 8. Edits, deletions and catching up

- When someone **edits** a message, memory is updated; when it is **deleted**, it leaves the memory index at once and is excluded from search even before the next indexing run.
- Conversation that happened while the bot was offline is filled in on reconnect, **up to the last 7 days** (`memory.backfill_days`). The bot does not reply to those late messages. A room that could not be read in one go is finished a few minutes later or at the next connection.
- Messages from people who withdrew memory consent (`/privacy`) are not collected, and what was already stored is deleted. Blocked people only stop getting replies; their messages are still collected to keep the room's context.

## Settings in the file

The console writes these into `config.yaml`. To write them yourself, for example with the token in an environment variable:

```yaml
discord:
  enabled: true
  token_ref: env:MASAMONG_DISCORD_TOKEN   # an environment variable, or the keychain:/file: reference the console made
  command_prefix: "!"
  register_commands: true                 # register slash commands at start
  message_content: true                   # needs Message Content Intent in the Developer Portal
  guild_ids: []                           # empty: global registration; server IDs: registered in those servers
instance:
  expected_bot_id: ""                     # when set, commands are not registered for a different bot's token
```
