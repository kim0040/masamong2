# Quick start

[한국어](https://github.com/kim0040/masamong2/wiki/빠른-시작) | **English**

At the end of this page the bot answers in your Discord server, and it is back after the computer restarts. You need Masamong installed ([Installation](https://github.com/kim0040/masamong2/wiki/Installation)), a computer that can stay on, a Discord account with a server that you own or may manage, and an API key of an AI service (a long password that lets Masamong use that service, usually paid in advance by card).

## Open the console

The console is where you set Masamong up. It is a page in your web browser that opens only on the computer that runs Masamong. There is no account or password to create.

After the first installation on a computer with a screen, it opens by itself. Later, open it like this:

| Your computer | How to open the console |
|---|---|
| Windows | **Masamong** in the Start menu, or the icon next to the clock |
| Mac | **Masamong** in the Applications folder of your home folder, or the icon in the menu bar |
| Linux with a desktop | **Masamong** in the applications menu |
| Any of these | Type `masamong open` in a terminal (the window where you type commands: PowerShell on Windows, Terminal on a Mac) |
| A server without a screen | On your own computer, with Masamong installed there too: `masamong connect user@server`, where `user@server` is what you write after `ssh` ([Admin console](https://github.com/kim0040/masamong2/wiki/Admin-Console)) |

If the terminal says that `masamong` is not found, open a new terminal window, or use the full path: `~/.local/bin/masamong open` on macOS and Linux, `& "$env:LOCALAPPDATA\Programs\Masamong\masamong.exe" open` in PowerShell.

## The first setup

![The setup screen](https://github.com/kim0040/masamong2/raw/main/docs/images/readme/en/setup.png)

The setup page takes you through five steps. You can leave at any point. As long as the key, Discord or the room is missing, **Continue the setup** on the Home page goes on where you stopped.

1. **Basics.** Pick the **Bot's language**, the language the bot answers in, and press **Start**. The name, the data folder and the security settings are folded away and can stay as they are.
2. **AI key.** Paste your key and press **Save key**. How to get one is [below](#get-an-ai-key). It worked when the page says **Connected**. Press **Next**.
3. **Discord.** Make a bot on Discord's site and copy its token, a long password for the bot ([Make the bot](https://github.com/kim0040/masamong2/wiki/Connecting-Discord#1-make-the-bot)). Paste it here and press **Save and enable**. On a first setup the service then restarts by itself; if the page shows **Restart now**, press it. Then press **Open the invite in Discord** and add the bot to your server. It worked when the page says that your bot is online on Discord.
4. **First room.** Pick the **Channel where the bot answers** (Masamong calls a channel a room). Leave **Reply mode** on **When mentioned**, look at **Bot names** (the names it listens to) and press **Save room**. If something would still keep the bot silent there, the page lists it.
5. **Say hello.** Call the bot in Discord, as described [below](#say-hello-and-keep-the-bot-running).

> [!TIP]
> To look around before you enter anything, press **Try practice mode**. It needs no key and no Discord, costs nothing and is kept apart from your real data. A sample chat between four made-up friends is loaded, and **Ask in the lab** on the home page lets you ask about it. **Leave practice** ends it.

## Get an AI key

The bot's answers are written by an AI service, and the service charges for them. OpenRouter is the first choice on the page: one key reaches the models of many companies, and the models the bot uses are already chosen.

1. Sign up at <https://openrouter.ai>. You must be 18 or over.
2. Add credit at <https://openrouter.ai/settings/credits>. You pay in advance. $5 is the smallest amount; with the card fee it is about $5.80 before tax.
3. Make a new key at <https://openrouter.ai/settings/keys> and copy it. It is shown only once.
4. Paste it on the **AI key** step and press **Save key**. The page tests it and shows **Connected**.

**Do not use the key from the welcome screens.** It ends after 180 days.

**What it costs.** A reply usually costs less than one cent. How much a month comes to depends on how much people talk and on web searches; **Costs & limits** shows it day by day. The bot stops at the monthly budget, which is $10 unless you change it there.

**If you have not added credit.** An account that never bought credit has only a small free allowance: the key passes the test, then the bot soon stops. The page warns you: "The key works, but this account has never bought credit. The bot will stop answering very soon." Press **Add credit**, then **Check again**.

### A key from another company

1. Press **Use another company's key**, pick the company under **AI service**, paste the key and press **Save key**. The page shows **The key works**.
2. One more step: press **Use {name}'s recommended models** (the company's name stands where `{name}` is), look at the list and press **Use these models**. Now it shows **Connected**.

A company that shows its models even without a key, such as NanoGPT, stays at **Key unverified**. The bot's first answer then shows whether the key works.

- **Google Gemini** has a free key with daily limits. On the free tier Google uses the chats to improve its products, and people may read them. In the EEA, Switzerland and the UK a bot for other people needs the paid tier. You must be 18 or over.
- **Anthropic** has no embedding model (memory search by meaning needs one) and no picture model. Add an OpenRouter, Gemini or OpenAI key for those later under **Connections**.

Keys go into the console. Never paste a key into a chat or an issue.

## Say hello, and keep the bot running

1. On the **Say hello** step, open your room in Discord (**Open Discord**).
2. Type `@`, pick the bot from the list and say hello. You can also copy the line that the page offers.
3. The page changes from **Waiting for your call in Discord** to **The bot answered**. If there is no answer after a minute, press **Why no answer?** on the same page.
4. Under **Keep the bot running**, turn on **Start when I log in** (on a server: **Start with the server**). Without it the bot stays off after the computer restarts. The command `masamong autostart on` does the same. If the page of a Linux server shows a command below the switch, log in to the server with `ssh` and run it there once.
5. Press **Start using Masamong**.

The bot answers only while the computer is on and awake. If it goes to sleep, the bot is silent. You can close the browser and the terminal; to come back, see [Open the console](#open-the-console).

Tell the people in the channel that the bot is there. You can copy this and post it:

```text
There is a bot in this channel now. It reads what we write here and remembers it, so that it can answer questions about it later. What it needs to answer and to remember goes to an AI service. If you do not want to be remembered, type /privacy and choose "withdraw" and "memory": your stored messages are then deleted too. /forgetme deletes what the bot has noted about you in this server.
```

## What next

- **Memory:** bring in an old KakaoTalk chat ([Memory blocks](https://github.com/kim0040/masamong2/wiki/Memory-Blocks)).
- **Tools:** add keys for Korean weather, places and web search ([Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits#keys-for-korean-weather-places-and-web-search)).
- **Budget:** set the monthly budget and daily limits under **Costs & limits** ([Usage limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits#usage-limits)).
- **Backup:** make a first one under **Maintenance** ([Storage and backup](https://github.com/kim0040/masamong2/wiki/Storage-and-Backup#backup-and-restore)).
- **A look at how it is doing:** **Home** shows the **Getting started** list and anything that needs attention, **Conversations** shows how each reply was made (what the bot understood, which tools and memory it used), and `masamong doctor` in a terminal lists likely problems.
- **Something does not work:** [Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting).

## More about models, keys and reply modes

**Models.** The bot uses a model for each job. With OpenRouter these are set from the start:

| Role | Job | Default model |
|---|---|---|
| `response` | The reply people see | `deepseek/deepseek-v4.1-flash` |
| `planner` | Understanding the message and picking tools | `openai/gpt-5.6-luna` |
| `summary` | Summaries of memory snippets | `deepseek/deepseek-v4.1-flash` |
| `embed` | Vectors for searching memory by meaning | `qwen/qwen3-embedding-8b` |
| `rerank` | Reordering search results | `voyageai/rerank-2.5-lite` |

Besides OpenRouter the setup offers Google Gemini, OpenAI, Anthropic, CometAPI, NanoGPT and OpenGateway (CometAPI, NanoGPT and OpenGateway sell the models of many companies behind one key). Change models at any time under **Connections → Models**. With token prices filled in, costs are counted even when a company does not report them.

**Where keys are kept.**

| System | Where | Protection |
|---|---|---|
| macOS | Keychain | The system key store |
| Windows | Credential Manager (an entry `masamong/<account>`) | Windows' own store for your user account |
| Linux · FreeBSD | A file in the data folder (`secrets/`) | Only your user can read it (`0600`); the file is **not encrypted** |

`MASAMONG_SECRET_STORE=file` makes macOS and Windows use such files too. Files are protected by permissions only, so use full-disk encryption on a laptop ([Security and privacy](https://github.com/kim0040/masamong2/wiki/Security-and-Privacy)).

**A key from the environment.** Instead of the console, a key can come from an environment variable, for people who start Masamong from their own scripts. The variable must exist in the process that **starts** the service, so stop it, set the variable and start it again:

```bash
# macOS · Linux
masamong stop
export MASAMONG_OPENROUTER_KEY=sk-or-...   # Gemini: MASAMONG_GEMINI_KEY, OpenAI: MASAMONG_OPENAI_KEY
masamong start
```

```powershell
# Windows PowerShell: this window only
masamong stop
$env:MASAMONG_OPENROUTER_KEY = 'sk-or-...'
masamong start

# or for every new process of your user (then open a new PowerShell and run masamong start)
[Environment]::SetEnvironmentVariable('MASAMONG_OPENROUTER_KEY', 'sk-or-...', 'User')
```

A service started from the icon or at login does not see variables that you set in a terminal window, so on Windows the console is usually the easier place.

**Reply modes.** Change them per room under **Servers & rooms**.

| Reply mode | What the bot does |
|---|---|
| **When mentioned** (`mention`, what the setup proposes) | Answers when it is called by name, @mentioned, or when someone replies to its message |
| **Every message** (`always`) | Considers every message in the room; costs the most |
| **Commands only** (`command`) | Only `!` and slash (`/`) commands. A channel that is not saved as a room behaves like this |
| **Off** (`off`) | Does not answer conversation in the room (it can still keep collecting it; commands still work) |

**About the console address and sign-in.**

- `masamong open` starts the background service if it is not running and opens a one-time sign-in link. The console listens on `http://127.0.0.1:8787` only and cannot be reached from other machines. Where no browser can be opened, the link is printed in the terminal.
- If the console asks you to sign in again, it shows the command for your system. The sign-in token is the file `admin/web-token` in the data folder (Windows: `%APPDATA%\Masamong\admin\web-token`; `masamong admin token` prints it).
- Without JavaScript or a full browser, `http://127.0.0.1:8787/lite` shows the state and can restart the service.
