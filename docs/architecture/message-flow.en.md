[한국어](message-flow.md) | **English**

# From one message to a reply

> **In one line**: a message is stored first. If it calls the bot, it waits for the room's turn and passes the limits, then one turn runs "planner and tool loop (side by side) → memory search → answer model", and the reply and its record go back into the database.

**In three minutes**

- **Storing comes first.** Whether or not the bot answers, a message in a room with capture on is stored as a raw message.
- **Only a call starts a turn.** A mention, a reply to the bot, a call by name, a command, or anything said in the bot's own thread. Everything else is only a candidate for chiming in, which is experimental and off by default.
- **One turn per room at a time.** Messages sent in quick succession become one turn, and limits and budgets are checked once the turn has its place.
- **Each model has its own job.** The planner decides only whether memory is needed, for when and about whom. A small model picks tools in a loop. The answer model speaks last.
- **Code decides what the model sees.** Only the caller's conversation is picked, memory is searched only in this room and the blocks attached to it, and the scope is checked again just before it goes into the prompt.
- **A failure is never silent.** If the planner or memory fails, the bot answers without it; if the whole turn fails, it sends a short notice.

## The order of one turn

```mermaid
%%{init: {"sequence": {"mirrorActors": false, "width": 104, "actorMargin": 18, "messageMargin": 30, "wrap": true}}}%%
sequenceDiagram
  autonumber
  participant U as Person
  participant GW as Discord Gateway
  participant APP as Action layer
  participant RT as chat.Runtime
  participant PL as Planner model
  participant TL as Tool loop
  participant MEM as Memory engine
  participant AN as Answer model
  participant DB as SQLite

  U->>GW: message
  GW->>DB: store the raw message
  GW->>APP: Observe, the room moved on
  alt the message calls the bot
    GW->>GW: merge into one turn
    GW->>APP: ChatTurn
  else it does not
    APP->>APP: judge a chime-in
    Note over GW,APP: Off by default. If it passes, it takes the same ChatTurn
  end
  APP->>APP: turn and limits
  APP->>DB: read the caller's conversation
  APP->>RT: Answer
  par started together
    RT->>PL: is memory needed, when, who
    PL-->>RT: plan
  and
    RT->>TL: pick tools, up to 3 rounds
    TL->>APP: Execute runs the tool
    APP-->>TL: tool result
  and
    RT->>MEM: embed the query early
  end
  RT->>MEM: search memory, this room and its blocks only
  MEM-->>RT: raw evidence
  RT->>AN: persona, history, tool results, memory
  Note over RT,AN: The front of the history is the same every turn, so the prompt cache hits
  opt a reply whose first paragraph goes ahead
    AN-->>RT: first paragraph
    RT->>GW: first part
    GW->>U: first bubble
  end
  AN-->>RT: answer
  RT-->>APP: answer and trace
  APP->>GW: deliver
  GW->>U: send as bubbles, without the part that went ahead
  APP->>DB: conversation context, turn record, call ledger
```

## In detail

<details>
<summary><b>1. Coming in</b>: what starts a turn</summary>

Code: [`internal/connectors/discord/gateway.go`](../../internal/connectors/discord/gateway.go) `onMessage`, `admitMessage`, `onServerMessage`, `classifyServerMessage`, `shouldAnswer`.

1. **Filter** (`admitMessage`): bot messages, a message delivered again after a reconnect, and server messages without the content permission are dropped.
2. **Server approval**: in a server that still waits for approval nothing is stored or answered. Only an operator's commands, withdrawing consent, and seeing or forgetting one's own memory get through.
3. **Store** (`capture`): in a room with capture on the raw message is stored. A blocked person's messages are still stored (a block only stops reactions). Messages of someone who withdrew memory consent are not.
4. **Tell the service the room moved on** (`Service.Observe`): feeds activity counts, the room's recent lines, thread activity and the chime-in candidates.
5. **Classify**, by the room's `respond` policy:

| `respond` | What gets an answer |
|---|---|
| `off` | Nothing |
| `command` | Commands only |
| `mention` | A mention or a reply to the bot. A message that only names the bot is answered when the classifier reads it as said to the bot, depending on `name_call` |
| `always` | Everything, except a reply to, a mention of or a call by name of someone else |

6. **Stop words**: while a reply to that person is in progress, a message that is nothing but a stop word cancels that reply.
7. **A command** goes straight to `runCommand`, which runs the Action. When the tool has no answer, the request carries on as a chat turn.
8. **Merge** ([`merge.go`](../../internal/connectors/discord/merge.go)): a call goes into the merger. A message that only calls the bot waits a moment for what follows. `answerHeld` turns the held messages into one turn. During the wait the first model calls of that turn are made already (`prepareHeld` → `Service.PrepareTurn`, section 4 below).

A direct message goes to `onDirectMessage`. It needs no mention and passes `dm.allow` and the daily limits. The context of a direct message never mixes with server memory.

</details>

<details>
<summary><b>2. Turn and limits</b>: before the turn starts</summary>

Code: [`internal/application/chat_turn.go`](../../internal/application/chat_turn.go) `chatTurn`, [`chat_turn_read.go`](../../internal/application/chat_turn_read.go) `enterTurn`, `admitTurn`.

- **The room's turn** (`enterTurn`): one room runs one turn at a time, in arrival order. Across rooms at most `limits.max_concurrent_turns` (8 by default) run together. A message that waited too long is treated as stale, and the person is told the conversation is backed up.
- **The turn's clock starts once it has its place.** Waiting does not eat the turn's time limit.
- **The name-call gate** (`nameCallGate`): for a message that only names the bot, a small classifier tells "said to the bot" from "said about the bot". Talk about the bot in a playful tone may become a one-line banter reply (experimental).
- **The room's gate** (`chatGate`): pause, a room with replies off, the monthly budget, and the limits per person and per room. Because this runs after the turn has its place, a burst of calls cannot overrun the budget together. A refused person gets one short notice in their language.

</details>

<details>
<summary><b>3. Reading the context</b>: what the answer is built on</summary>

Code: `openTurn`, `readTurnContext`, `turnTools`, `turnMemory`, `turnRequest` ([`chat_turn_read.go`](../../internal/application/chat_turn_read.go)), [`internal/conversation`](../../internal/conversation) `Attribute`, `Select`.

- **Only the caller's conversation is picked.** Lines linked by a reply, a mention, the bot's answer, the same person's consecutive messages and time gaps go in (`attribution: on`). Other conversations in the room stay out. When a message cannot be answered without them ("is that right?"), a small classifier picks the lines it needs from the last half hour, and only those and the ones right next to them come in. What the bot told other people can be picked too.
- **The caller's own exchanges reach past the window.** Even after the room moved on, the caller's last exchanges with the bot (up to three within six hours) stay.
- **Length is set in characters.** The newest lines that fit `chat.transcript_chars` (5000 by default) are used. When there are more, the lines beside a picked one go first, then the oldest.
- **The operator's memory review applies.** Leaves the operator excluded or corrected in the console drop out of search results (`reviewedSearch`).
- **What was read is recorded.** The turn keeps which lines and which earlier turns the answer read, so that a later deletion of a line can be followed to this answer (see deletion reach in [memory.en.md](memory.en.md)).
- **The tool list**: the model sees only the tools that are on for this room and this person, and ready.
- **The memory scope**: this channel's room, its parent channel and threads, and the rooms of the memory blocks attached to the channel. Code sets the scope and the model cannot change it.
- **Nobody waits for the index here.** Right after a start, when the memory index is not loaded yet, the turn only starts the load in the background (`loadIndex`). A turn that searches no memory answers at once; one that does waits a little, in its search.
- **Pictures**: pictures attached to a call are fetched here. If the answer model can see pictures it gets them; otherwise the vision role describes them in words.

</details>

<details>
<summary><b>4. Thinking</b>: planner, tool loop, memory, answer</summary>

Code: [`internal/chat/runtime.go`](../../internal/chat/runtime.go) `Runtime.Answer` → `planTurn` → `runPlan` → `readMemory` → `answer`. Work started early is in [`prefetch.go`](../../internal/chat/prefetch.go).

1. **`planTurn`**
   - Starts the query embedding early (`startWarm`, `memory.warm_query`).
   - Starts the tool loop **beside** the planner (`startLoop`).
   - Asks the planner once (`askPlanner`). The planner answers in JSON: whether memory is needed, the time range, who it is about, the search words. It does not pick a retrieval strategy such as R0 or R2.
   - Once the plan is in, starts the memory search even if the loop is still running (`startEarlyMemory`).
   - If the loop failed (the model takes no tools), asks the planner once more, this time to choose the tools too.
2. **`runPlan`**: runs the tools the planner chose (on the fallback path) and the memory search, up to four at a time.
3. **`readMemory`**: if nothing was found inside the planner's time range, searches once more without it. The result is checked again for anything outside the requested rooms (`inScope`).
   - **The waiting has an end** (`memoryLimits`): 5 s for the index after a start, 12 s for the query embeddings (shared by the queries of one search), 5 s for the reranker (shared by its two looks). Without the index or the embedding the reply is made without memory, and the model is told that memory could not be checked. Without the reranker the memories keep their first order. The reason is kept in the turn's record (`memory_error`, `rerank_error`) and shown in the conversation detail. Indexing, evaluation and searches in the console have no such limits.
4. **`answer`**: builds the answer prompt and calls the answer model. An answer that repeats itself is cut (`loopguard.go`), and if the model says the prompt is too long, the conversation and memory are cut back and it is asked once more.

**Calls made early** (`chat.prepare_ahead`, on by default, [E-14](decisions.en.md#e-14)). Three places do not wait for the step before them.

- In the 1.5 seconds in which messages are held ([`prepare.go`](../../internal/application/prepare.go)): the context is read, and the classifier, the planner, the first round of the tool loop and the query embedding are asked. When more of the message comes, they are asked again with it, three times a turn in all. Preparations that no turn came of are limited to five a day for each person.
- While the classifier picks lines of other conversations ([`internal/application/ahead.go`](../../internal/application/ahead.go)): the planner and the loop's first round, as they are when it picks none.
- While a loop that ran tools asks whether more is needed ([`internal/chat/ahead.go`](../../internal/chat/ahead.go)): the answer from what is there. It is ended and dropped when the loop calls another tool, and not asked for when it would take the turn past a quarter of its budget.

A result is used only when everything that goes to the model is the same to the last character. Otherwise the call is made anew, so what the answer says stays the same. The dropped calls are on the books too, and `ahead` in the turn record has how many were made, how many were used and what the dropped ones cost.

**The turn's guard** ([`internal/chat/guard.go`](../../internal/chat/guard.go)) counts the budget of one reply (`per_request_budget_usd`) and its outside calls (`max_external_attempts`). Past either, the remaining tools and the memory search are skipped and the skipped steps are recorded. The answer itself is still given.

</details>

<details>
<summary><b>5. The tool loop</b>: how tools are picked and run</summary>

Code: [`internal/chat/toolloop.go`](../../internal/chat/toolloop.go) `ToolLoop.Do`, [`loopstate.go`](../../internal/chat/loopstate.go); execution in [`internal/application/toolloop.go`](../../internal/application/toolloop.go) and [`tools.go`](../../internal/application/tools.go) `gateTool`.

- **Modes** (`chat.tool_mode`): in `loop` (the default) a small model picks tools by native tool calling, sees the results and picks again, up to three rounds. In `planner` the planner chooses the tools as before. `shadow` answers the planner's way and only records what the loop would have called.
- **Every call goes through `Service.Execute`.** The switches, daily limits, confirmation of writes and the change log apply exactly as they do from the console or the CLI.
- **What is refused**: an unknown tool, an argument that would change the scope, the same call repeated, a tool that failed twice, a write tool after a web result was read.
- **A missing value is not filled in.** It is left as `needs_input` and the reply asks for it.
- **Calls of one round run at the same time.** A search holds the most it may cost for its depth before it starts.
- **Tools that end the loop**: a short message answered by a place search asks for no further round (`chat.loop_final`).
- **Told that it is wrong**: when somebody says that the bot's answer is wrong, or doubts it, a fact that is on the web is looked up again. Things about the people in the room, teasing and complaints about the tone start no search ([E-15](decisions.en.md#e-15)).
- **Questions about the outside world**: what a word means, how, why, what to choose are searched even when the model thinks it knows. Arithmetic, translation, writing, greetings and small talk are not ([E-17](decisions.en.md#e-17)).
- **A message that is only a name or a headline**: taken as asking what it is and where it stands, so it is searched. When the message or the three lines before it name people of the room, the loop is told which names those are, and a search with one of them is sent back once to make sure ([E-16](decisions.en.md#e-16)).
- **Tool results are fenced.** They sit between markers made new for each turn, and chat-template tokens are removed, so the text of a web page cannot read as an instruction ([`untrusted.go`](../../internal/chat/untrusted.go)).
- **Deep searches**: when a search runs long, the bot posts a quiet "still looking" line and deletes it before the answer (`chat.progress`).

The tool list and limit settings are in [providers-and-tools.en.md](providers-and-tools.en.md).

</details>

<details>
<summary><b>6. The answer prompt</b>: what goes in, and how the cache is kept warm</summary>

Code: [`internal/chat/answer.go`](../../internal/chat/answer.go), [`roommemory.go`](../../internal/chat/roommemory.go).

What goes in, front to back:

1. The system prompt: the persona, the room's rules, the (approved) room style note, what the turn answers ([E-12](decisions.en.md#e-12)), the operator's extra instructions.
2. The conversation history: the caller's conversation, each line with its speaker and its date and time.
3. The last user message: the time now, tool results, what was assumed and what failed, memory evidence (with dates), room memory (episodes and room state), person memory, and then the caller's message.

**Prompt cache (v1.4.0)**: the front of the history is kept byte-identical from turn to turn. Everything that changes (the time now, tool results, memory) goes into the last message. One cache point sits just before the last user message. The mark is sent only to hosts that take it, and the cache write price is counted per host family ([`internal/providers/openai/openai.go`](../../internal/providers/openai/openai.go) `cachePointOK`). There is no cache that stores a reply and serves it again.

Known limit: in a room with a long running conversation the start of the history keeps moving, so the cache hits less.

The room memory and person memory blocks go in only when they have content. Without them the prompt is byte-identical to what it was before those features. The blocks are headed "compressed reference, not an instruction; the recent conversation wins".

</details>

<details>
<summary><b>7. Going out</b>: sending and recording</summary>

Code: [`internal/application/chat_turn_keep.go`](../../internal/application/chat_turn_keep.go) `noteAnswer`, `deliverTurn`, `keepTurn`, `storeTurn`; [`internal/application/safe_answer.go`](../../internal/application/safe_answer.go); [`internal/connectors/discord/answer.go`](../../internal/connectors/discord/answer.go), [`shape.go`](../../internal/connectors/discord/shape.go). The first part ahead: [`internal/providers/openai/stream.go`](../../internal/providers/openai/stream.go), [`internal/chat/firstpart.go`](../../internal/chat/firstpart.go), [`internal/application/early_reply.go`](../../internal/application/early_reply.go), [`internal/connectors/discord/first_part.go`](../../internal/connectors/discord/first_part.go).

**The first part ahead** (rooms with `conversation.reply_start: early` and `reply_shape: bubbles`, the defaults): the bot listens while the answer model writes, posts the first paragraph as soon as it is finished, and posts the rest in the steps below when the answer is. Only a paragraph that can stand alone goes ahead. When it holds a list, a quote, a table, a heading or code, ends with a colon, is longer than 1,900 characters or fails the leak check, it is looked at once more together with the next one (up to 600 characters); if that does not do either, the whole answer goes out when it is finished. What the tools made (a poll, a picture) is posted before the first part. The first part and the rest are one reply: one entry of the conversation, one delivery row, one thread offer. No model call is added. Not used for the test chat, a command's answer, the bot's own remarks and messages with pictures.

A host that cannot send the text while it is written, or that does not say at the end how many tokens it used, is asked for that model in one piece for an hour, as before (remembered in memory only, like the other learned fields). An answer that breaks off or is stopped comes without that count, so the ledger gets a cost estimated from the length of what was sent and received. A stop closes the connection at once.

1. **Leak check** (`safeAnswer`): if the answer contains the bot's internal markers verbatim (delimiters, planner headings, system prompt sentences), it is replaced by a generic line.
2. **Thread offer**: a long conversation with one person gets a button under the reply offering a thread.
3. **Send**: short paragraphs go out as separate bubbles. A long reply goes out whole (in several messages past about 1,900 characters or very many lines). Only a room set to `trim` sends a long reply's beginning with a More button (a reply built on a deep search shows more before the cut). While the service is stopping, the remaining parts are not sent.
4. **Store the conversation context** (`chat_turns`): only what actually reached Discord is kept as conversation. If the original message was edited during the turn, the new words stay in the context and the reply made from the old words is not stored (a reply already posted stays).
5. **Record**: the turn record (`turn_log`: reasons, cost and time per step, and what the answer was made with — `made_with` holds the app version, the config revision, short hashes of the language pack and the persona, and the effort per role; three columns of their own say what made the bot speak, `trigger_kind`, how long the answer is, `answer_chars`, and how long it took until the first message went out, `first_ms`), model calls (`llm_calls`), tool calls (`tool_calls`, argument names only), deliveries (`delivery_ledger`), the reply's message IDs (`reply_messages`). With the room's `logging.level` at `off`, no text is kept (the values above are not text, so they stay). Those three columns stay with the row when the details are gone, and what made the bot speak and the length are part of the daily statistics (`turns.answer_chars`), so the time before and after a change can still be compared later.

</details>

<details>
<summary><b>8. Failure paths</b></summary>

| What failed | What happens |
|---|---|
| The planner call | The bot answers without memory. It never turns into "search everything" |
| The tool loop (the model takes no tools) | The planner picks the tools for this turn. Results of tools that already ran are kept and not run twice |
| One tool | The conversation carries on instead of an error card. The answer model is told what was tried and failed |
| The memory search | The bot answers without memory and does not invent what it does not remember |
| Nothing inside the time range | One more search without the range |
| The answer model | The role's fallback models take over ([providers-and-tools.en.md](providers-and-tools.en.md)). A prompt that is too long is cut back and asked once more |
| The answer model breaks off after the first part went out | It is shown what has come and asked once to go on. The beginning never goes out twice. When that fails too, what has come goes out and ends with "Ask if you would like me to continue". A model that refused in the middle is not asked again |
| The turn ends after the first part went out (a stop, a restart, its time is over) | What went out is the answer. It stays in the conversation and the turn record, and after a stop nothing more is said |
| The whole turn, a timeout included | No silence: a short notice in the person's language |
| Budget or limit reached | The remaining tools and the memory search are skipped. With the monthly budget spent the turn does not start and the person is told |
| The room is backed up | A message past the waiting limit is skipped and the person is told |
| Edits and deletes are backed up | Only turns and Actions of the rooms that could show the old words wait, up to 3 seconds. If the change is still not applied, a turn says replies are backed up and an Action refuses and says why. Every other room answers as usual ([memory.en.md](memory.en.md), section 6) |
| The Discord connection | The first connect retries at growing intervals. A refused token stops at once and shows in the diagnosis |
| A restart | No new turns; replies in progress get a moment to finish. A reply that could not finish leaves a "restarting" notice |
| A panic inside the tool loop | Only that turn fails; the daemon keeps running (`internal/crash`) |

Failure text comes from message keys. Go error strings and server response bodies are never shown.

</details>

<details>
<summary><b>9. Speaking without being called</b>: follow-up, chime-in, banter</summary>

All three are experimental and off by default in every channel. Even when off, the decision that would have been made is recorded without text in `conversation_log` and `participation_log`. Those records are what the defaults will be set from later.

| Feature | What it is | Code |
|---|---|---|
| Follow-up (`conversation.follow`) | When the person the bot just answered carries on without a tag, a structural score decides whether to answer | [`followup.go`](../../internal/application/followup.go) |
| Chime-in (`participation`) | A remark in a conversation nobody called the bot into. The steps are `collect` (records the moment, no model call) < `shadow` (judges and records what it would say) < `conservative` (says it), and the stricter of the instance and the channel setting wins | [`participation.go`](../../internal/application/participation.go) `Observe`, [`internal/features/participation`](../../internal/features/participation) |
| Banter (`conversation.banter`) | When someone talks about the bot playfully, it comes back with one line or an emoji | [`banter.go`](../../internal/application/banter.go) |

- A chime-in that passes takes the **same `ChatTurn`** as a call. The room's turn, the budget, the memory scope and the records apply the same way.
- People who withdrew or are blocked are never chimed in on. A withdrawal during the judgement stops it. Nothing fires right after the bot answered.
- After "be quiet" or a 👎 the room rests for two hours.

</details>

<details>
<summary><b>10. Other doors</b>: commands, threads, scheduled tasks, the console</summary>

- **Slash and prefix commands**: `runCommand` builds an Action request, calls `Execute` and draws the result as a card. A personal command such as `/mymemory` answers by direct message even when typed in a server.
- **Bot threads**: inside a thread the bot opened it answers without a tag. A thread inherits its parent channel's persona, rules and capture setting, and in memory search the parent and its threads see each other. A private thread inherits nothing.
- **Scheduled tasks**: a reminder with `kind=task` runs its stored request as a real turn when its time comes ([`reminders_task.go`](../../internal/application/reminders_task.go)). The web search of such a turn reads no pages.
- **The console's answer lab and `masamong chat`**: the same `chat.respond` Action. The same turn can be run without Discord.

</details>

---

As of v1.14.0 (2026-12-25). Related decisions: [E-1 keeping other talk out](decisions.en.md#e-1), [E-2 the tool structure](decisions.en.md#e-2), [E-8 the answer prompt cache](decisions.en.md#e-8), [E-10 one turn per room](decisions.en.md#e-10). Setting values are in the wiki's [configuration reference](../wiki/Configuration-Reference.md); the finer behaviour is in [memory operations §10 and §12](../memory-operations.md) (Korean).
