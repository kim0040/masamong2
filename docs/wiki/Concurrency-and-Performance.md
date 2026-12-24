# Concurrency and performance

[한국어](https://github.com/kim0040/masamong2/wiki/동시-처리와-성능) | **English**

Masamong does not handle requests one at a time. Discord messages, slash commands, buttons, console requests and background work (indexing, backups) all run **at the same time**. This page explains what runs how, how much it takes, and how to tune it.

## At a glance

| Situation | Behavior |
|---|---|
| Messages arrive in different rooms at once | Answered **in parallel** |
| Messages arrive one after another in one room | Answered **in arrival order**, one at a time; the second answer knows the first conversation |
| Replies at the same time | At most `limits.max_concurrent_turns` (default **8**); the rest wait their turn |
| A burst in one room | One running plus four waiting; beyond that messages are **skipped quietly** (anti-flood) |
| Slash and `!` commands | Each handled independently, in parallel |
| Many people press poll buttons at once | **Every vote is recorded** |
| Settings change in the console during a conversation | Replies in progress finish without errors; the new settings apply from the next reply at the latest |
| Settings change from the console and Discord at once | Applied in turn; neither overwrites the other |
| Stop or restart | Replies in progress get up to 15 seconds before the database closes |

## The path of one reply

```
Discord message
  → wait for the room's turn (until the earlier reply in that room is done)
  → wait for a free slot (max_concurrent_turns)
  → check limits and budget (including what earlier replies just spent)
  → planner model → tools + memory search (together) → reply model
  → send to Discord, store the conversation record
```

Different tool calls in one reply (such as the weather and a stock quote) and the memory search run **together**, at most 4 at a time. Calls with the same tool name run one at a time in model order, preserving usage and cooldown reservation order. The exceptions are lookups that may run beside themselves (weather, disasters, finance, web search, places, link reading): the searches and other lookups of one loop round run at once. Results also keep model order. Calls that have not started when the turn is cancelled return `cancelled` and give back their call reservations. A panic makes only that call `unavailable`; its ledger records the partial cost and failure class exactly once.

Planner, loop and answer models reserve their call count when they start and add cost when they finish. Optional work is admitted in model or plan order. With a money cap, admission waits for all models in flight to finish so their costs are included; the wait follows cancellation. With the defaults (`chat.tool_mode: loop`, `limits.per_request_budget_usd: 0.15`) the first loop round's tools therefore start after the planner model that started alongside it has finished; the extra time is the difference between the two models' response times, longer if the planner is in a retry backoff (a deliberate, conservative choice). A tool that spends money and whose fee is not known in advance (a picture, a summary, a fortune) also finishes before the next call is admitted. A web search, and the quote's search fallback, instead **hold** the most they may pay while they run (the sum over the search order of each service's list price at the search's depth; see [Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits#web-search-depth-pages-and-cost)), so searches of one round do not wait for each other; a call that the money cap would refuse with those holds counted waits until a hold is released. A deep search holds far more than it usually pays, so the memory search is told the budget less what is held, and waits for a hold that would otherwise leave its reranker without budget. This allows no more optional calls than sequential execution.

The memory search starts when the planner has answered, without waiting for the whole tool loop (while the loop is still running). The call count does not hold it back, only the money cap does. With or without a cap it starts once the model call and the paying tools in flight at that moment have finished. Its rerank budget is `memory.turn_budget_usd` less what the turn has really spent by then, and with $0.005 left it reranks. What a running loop may still spend is not taken off. If the loop fails its first round, the planner plans again and its memory decision changes, the earlier search is cancelled, its cost is kept and the search follows the new plan. A turn with memory on also starts embedding its message when it begins. Callers asking for the same query wait for the request under way, and a planner that picks no memory cancels it at once. This call uses none of the turn's call count and is on the call ledger (embedding). Dry runs, practice mode, an embedding provider with a `daily_limit` and the messages of a person who withdrew memory consent do not start it ahead.

The 1–4 request caps for external services (Finnhub, KMA, exchange rates, Jina Reader and others) use a process-wide shared governor. Its identity is the provider kind (the canonical provider ID, rather than a config entry's alias), base host and a non-reversible credential hash. Duplicate entries with the same host/key and multiple registries or services share slots. After configuration reload or capacity changes, requests still running on the old registry remain counted. Each HTTP attempt closes its body and releases its slot, including on panic; retry backoff runs outside the slot. KMA gets one request at a time, so a weather question, which has another source, waits at most 3 seconds for that slot and then goes to Open-Meteo: it is not held up when one of the bot's own earthquake or warning checks takes long. An in-flight cap is not a rate limit and does not guarantee requests per second or minute.

Limits and the monthly budget are checked **after** a reply's turn comes, so a burst of requests is far less likely to slip past the budget together. The budget is a soft cap, not a hard one: calls already in flight when it is reached still finish and can take the month slightly over it ([Known issues](https://github.com/kim0040/masamong2/blob/main/docs/KNOWN_ISSUES.md)). Waiting counts toward the reply's time limit (180 seconds for a Discord reply, sized for turns that draw a picture), and "typing…" is shown while waiting.

## Measured

Regression tests with a fake model server (a delay per call), all run with `go test -race`:

| Test | What it checks |
|---|---|
| `TestChatTurnsInDifferentChannelsRunInParallel` | 6 rooms at once finish in less than half the sequential time |
| `TestChatTurnsInOneChannelRunOneAtATime` | 5 messages in one room never overlap model calls |
| `TestMaxConcurrentTurnsBoundsModelCalls` | With a limit of 2, model calls never exceed 2 at once |
| `TestChannelBacklogRefusesInsteadOfQueueingForever` | 9 at once in one room → 5 answered, 4 refused |
| `TestChatTurnsWhileConfigChanges` | 6 setting changes during conversation → no races, no lost changes |
| `TestConcurrentPollVotesAreNeverLost`, `TestSimultaneousButtonVotesAllCount` | 12 simultaneous votes → all recorded |

For reference: with 0.3-second model responses, 20 replies sent at once across 4 rooms finished in about 1 second (about 12 seconds one by one).

## Tuning

### `limits.max_concurrent_turns`

How many replies call models at the same time (1–64, default 8).

| Size | Value | Why |
|---|---|---|
| A few personal or friends' servers | 4–8 (default) | Plenty, and it keeps costs from running away |
| Several busy servers | 12–24 | Check the model provider's requests-per-minute limit first |
| Free or cheap model plans | 2–4 | Hitting the provider's limit makes replies slow or fail |

```bash
masamong config show   # check the current value, then change it in the console's settings
```

Changes apply at once; replies already running are not affected.

### Flooding and cost

The concurrency limit only sets "how many at once". **How often** is set with tool limits ([Tools and limits](https://github.com/kim0040/masamong2/wiki/Tools-and-Limits)).

```bash
masamong tools configure --id chat.respond --cooldown_sec 3 --per_user_per_day 200
```

A cooldown like this is recommended for rooms set to `always`.

## Storage

Storage is one SQLite database (TiDB was switched off by the operator on 2026-09-28; see [Storage and backup](https://github.com/kim0040/masamong2/wiki/Storage-and-Backup)). Writes go through one connection in order; they are short, so they are not a bottleneck. Long reads and backups use separate connections.

Most of a reply's time is model calls (seconds) while database work takes milliseconds, so SQLite does not hold replies back. No database connection is held during a model call.

## One data folder = one daemon

A data folder is used by one daemon (`daemon.lock`). You cannot start several daemons on the same folder for more throughput, and you do not need to: one daemon already works in parallel. Run different bots from different data folders.

The `Running` probe checks whether a daemon or tray owns its lock without keeping that lock. On Unix, an owner retries briefly if its lock acquisition overlaps the probe, so checking status cannot make a starting process quit as a duplicate.

## Gateway startup and shutdown

READY and RESUMED callbacks enter the same work-admission guard as replies and commands. When shutdown begins, the gateway closes admission before waiting, so no new handler can join the drain; callbacks already admitted finish before the service closes its database.

## When something is off

- **Slow replies**: in the console's **Conversations**, the per-step times (`timing_ms`) show which step is slow. Usually it is the model provider. `queue_wait` (the wait for the channel's turn and a model slot), `first_send` (from the turn's start to the first bubble on screen) and `post_send` (the writes after sending) are kept too. A reply whose first paragraph went out ahead also has `first_part`, the time until that paragraph was written, and `early_start: true` in its record (the room setting `conversation.reply_start`). A turn starts 1.5 seconds after the person's last message, because people split one request over several (after a message that only calls the bot it waits up to 10 seconds, and never longer than 20 seconds in all). The first model calls are made during that wait already (`chat.prepare_ahead`); `ahead` in the turn record has how many were made early (`calls`), how many were used (`used`) and what the dropped ones cost (`lost_usd`). The answer that was started early has its own part, `answer` (`started`, `used`, `lost_usd`). The wait is `hold`, and `hold_first` counts from the first of several messages; `held_messages` says how many were answered as one. The reply times in Home and Statistics start after it. The steps that run at once (planner and tool loop, tools and memory search) are in the turn record's `spans` (start and end in ms from the turn's start) and `waited_on` (which side of the planner/tool-loop join finished last, `loop` or `planner`). If replies often wait for `max_concurrent_turns`, raise it.
- **Some messages get no reply**: if Conversations shows "limited" with `too many replies waiting in this channel`, the room's queue was full. That is the anti-flood working.
- Otherwise see [Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting).

Measured throughput, latency, resource use and sizing by scale are in [Load testing and long-running operation](https://github.com/kim0040/masamong2/wiki/Load-Testing-and-Long-Running).
