# Tools and limits

[한국어](https://github.com/kim0040/masamong2/wiki/도구와-한도) | **English**

Masamong's tools (weather, stocks and FX, web search, polls, memory search and more) can each be turned on or off, overridden per room, limited precisely, and extended with **custom HTTP tools without code**. Whichever way a tool is called — conversation, `!` prefix, `/` slash command, CLI or console — it passes through the same gateway: a tool switched off is blocked everywhere, and limits apply the same way everywhere.

## Built-in tools

| Tool ID | In chat | Prefix / slash command | Credentials / API key |
|---|---|---|---|
| `memory.search` | automatic | — | None (embeddings use the model key) |
| `weather.query` | yes | `!날씨`, `/weather` | Korea: KMA `MASAMONG_KMA_KEY` (falls back to Open-Meteo without it, or when KMA does not answer within seconds); elsewhere: no key |
| `disasters.query` | yes | `!특보`, `/alerts` | Korea only. KMA key. The automatic **disaster alerts** that post without being asked are described below |
| `places.search` | yes | `!장소`, `/places` | Korea only. Kakao REST key (the same one as Kakao search). Finds restaurants, cafes and shops on Kakao Map with name, address, phone and map link. "places near me" with no area makes it ask where. When the map does not know the name, it says that the results were found with fewer words, and a conversation about one particular shop or event looks on the web once more |
| `activity.ranking` (top talkers) | yes | `!랭킹`, `/ranking` | None. Who sent the most messages in this room (today, this week, this month, all time). Counts only; no message text is stored for it |
| `finance.quote` | yes | `!시세`, `/quote` | Finnhub `MASAMONG_FINNHUB_KEY`. Korean stocks and indexes the free plan lacks are answered from a web search, which the reply says |
| `finance.fx` | yes | `!환율`, `/fx` | Optional (`MASAMONG_EXCHANGERATE_KEY`) |
| `search.web` | yes | `!검색`, `/search` | At least one search service: Tavily, Linkup, Exa (AI search), Serper (Google), Brave (independent index), TinyFish (free up to 12,000 a day), Kakao (Daum). Used in order, falling over on failure; a service that is too slow is passed over, so it does not hold the turn. The model picks a depth (quick, standard, deep) and a topic (news, research); each service maps them to its own options, and for news the services with a news search go first. Depth, pages read, time limits and cost: [Web search depth, pages and cost](#web-search-depth-pages-and-cost). Different from `memory.search`, which searches the room's past |
| `web.read` (read a link) | yes (**opt-in**) | — | Optional (Jina Reader, 20 a minute without a key). Reads the page behind a link in the message for the answer. The link goes to an outside service, so it is off by default and turning it on shows what leaves. Internal addresses (localhost, private IPs) are never read |
| `polls.create` | yes | `!투표`, `/poll` | None (Discord's built-in polls) |
| `help.version` | yes | `!도움말`, `/help` | None ("what can you do?"). Lists only what is live: tools that can answer now (no key or no model means left out) and slash commands that are actually registered |
| `chat.respond` | — | — | **The reply engine itself.** A limit here caps the number of replies per day |
| `reminders.propose`, `reminders.update` | yes | `!알림`, `/remind`, `!알림목록`, `/reminders` | None. "Remind me about the meeting tomorrow at 3pm" works in plain conversation. When the time is ambiguous, a confirmation button (DM or the room) settles it before scheduling; nothing is sent twice. Can repeat (see below) |
| `summaries.channel` | yes | `!요약`, `/summary` | None (uses the summary model). Summarizes stored conversation incrementally. An edit, deletion or withdrawn memory consent in the channel drops the saved summary; the next request makes a new one |
| `images.generate` | yes | `!이미지`, `/image` | Needs the `image` model role. One at a time; default daily limits 10 per person, 30 per room, 50 overall; files kept for `retention.image_days` (14 days). **A picture asked for in chat is drawn in the background**: the bot answers at once that it is drawing, and posts the picture as a reply to the request when it is done (a short line if it fails). At most 3 pictures wait, a person has one at a time, and the same request from the same person is not drawn twice but waits for the first. A picture is dropped without a word if the channel is paused, the requester was blocked, or the requester deleted the request message (a picture whose request is gone is never posted); a short reconnect of the bot is waited out (up to 30 seconds), a channel where the bot cannot attach files is not drawn for at all, and waiting pictures are dropped when the bot stops. Turn off "Draw in the background when asked in chat" under Tools → Image generation → Settings (default parameters; `tools.images.generate.defaults.async: false`) and the answer waits for the picture instead. The `/image` command always waits. **Content control:** a request is first checked against a list of clearly sexual or violent words in the language packs (`image_blocked_words`, every language's list applies). That list is only a **fast reject**: a request that avoids those words is not caught by it, so it is not a safety filter and not a measure of coverage. The real control is the **image provider's own content filter**, so choose an image model and provider whose safety filter is on. Pictures also draw on the room's conversation memory ([Pictures and room memory](#pictures-and-room-memory)) |
| `fortune.query`, `fortune.subscribe` | — | `!운세`, `/fortune`, `!운세등록`, `!이번달운세`, `!올해운세`, `!구독`, `/zodiac` | Uses the model key. **Needs fortune consent.** Public rooms get a three-line summary; the detailed reading goes privately (DM or a message only you see). The morning briefing is prepared ahead and sent at each person's chosen time |
| `notices.status`, `notices.subscribe`, `transfer.recent` | — | `!공지`, `/notices`, `!공지등록`, `!편입`, `/transfer` | Korea only (Korean universities). None (reads public university pages). **Subscribing needs consent** (just listing recent notices does not). A daily DM briefing of new notices |

## Keys for Korean weather, places and web search

Some tools ask an outside service, and that service gives you a key (a long password). Put each key into the console: open **Connections**, find the service's card, press **Add key**, paste the key and save. The console tests it right away; **Test** asks again. Without these keys the bot still talks, and Korean weather comes from Open-Meteo.

### Korea Meteorological Administration (KMA)

Korean weather, weather warnings and earthquakes. Free, 10,000 calls a day. The site is in Korean.

1. Sign up at <https://apihub.kma.go.kr> and confirm your mobile number (required). A key from data.go.kr does **not** work here.
2. Apply (**활용신청**) for each of these three:
   - 예특보 → 단기예보 → **초단기실황조회** (`getUltraSrtNcst`): current weather
   - 예특보 → 특보 → **특보현황 조회** (`wrn_now_data`): weather warnings
   - 지진/화산 → **지진통보문조회** (`getEqkMsg`): earthquakes
3. Copy your key (**인증키**) from **마이페이지**.
4. In the console add it on the **KMA API Hub** card.

The test asks all three. If one is missing it says "The key works, but this is not applied for yet: …" and names it. Apply for that one and press **Test** again. Warnings and earthquakes need this key; Open-Meteo does not have them.

### Kakao

Places (restaurants, cafes, shops) and Daum web search.

1. Sign in at <https://developers.kakao.com> and make an app.
2. Copy the app's **REST API key**.
3. For places, turn on **카카오맵 → 사용 설정** (ON) in the same app. Only the first app of an account that turns it on has a free quota.
4. In the console add the key on the **Kakao (Daum web search)** card.

The test asks both. If the map is off it says "Web search works. To find places, turn on Kakao Map …".

### Web search

One of these services is enough. Some let you start free; how much, and what it costs after that, is on their price pages.

1. Choose a service and make an account: [Tavily](https://app.tavily.com/home), [Linkup](https://app.linkup.so/api-keys), [Exa](https://dashboard.exa.ai/api-keys), [Serper](https://serper.dev/api-keys), [Brave](https://api-dashboard.search.brave.com/app/keys), [TinyFish](https://agent.tinyfish.ai/api-keys) or Kakao (above).
2. Make a key on that page and copy it.
3. In the console add it on that service's card under **Connections → Web search & links**.

## More about some of the tools

### Web search depth, pages and cost

The model picks a **depth** for each `search.web` call: `quick` only when one current value (a price, the weather, a score, a date) is all that is needed; `standard` (the default) for ordinary questions; `deep` for summaries, comparisons, "why" or "how did it happen" questions with several sides, "in detail" or "look further" requests, and a follow-up saying the last answer was thin. A deep search may also pass 1–3 reworded `queries`; they run at the same service as the main query (a service that needs a request for each runs 2 of them). Services stay alternatives in `web_search.order`: the first that answers is the answer, and results of different services are never mixed.

| Depth | Exa | Linkup | Tavily | Brave | TinyFish | Kakao | Serper |
|---|---|---|---|---|---|---|---|
| quick | instant | flash | fast | web | one page | Daum web | one Google page |
| standard | auto | standard | basic, with chunks | web + extra snippets | one page | Daum web | one Google page |
| deep | deep-lite + `additionalQueries` | deep | advanced, with chunks | LLM context (text from the pages) | one page | Daum web + Daum blogs | one Google page |

- **Topic.** The model gives `topic=news` only when it looks for press coverage and `topic=research` for papers and studies; official notices, admissions and job postings, schedules, prices, records, people and places are ordinary searches (an official notice of a school or agency puts `site:domain` in the query). Each service searches papers its own way: Exa with `category: research paper`, TinyFish with `domain_type=research_paper` (authors, venue and year; for recent papers, from the year the window starts), Serper with Google Scholar (`/scholar`; Scholar takes no time window, so for recent papers it keeps those from the year the window starts). Tavily prefers scholarly sites (arXiv, DBpia, KCI, RISS and others) and still searches the rest of the web (`include_domains_mode: prefer`); Linkup, Brave and Kakao add the word for papers ("논문", or "paper" for a query in another language). A research search does not change the order of the services.
- **Query clean-up.** The names people call the bot by (`instance.bot_names`, for example "마사몽") are taken out of what is searched ("마사몽 젠슨황 근황" searches "젠슨황 근황"); a name of several words and a quoted or called name ("마사몽아") are taken out too; a query that is only the name, and another word that starts with it ("마사몽2"), are kept, and the result keeps the query as it was asked. Results of one site with the same title and snippet are merged into one, whatever their addresses; a title under eight characters or a snippet under twenty is too short to tell a copy from another notice, so those are kept apart.
- **Time limits.** One service gets 8 s (quick), 10 s (standard) or 15 s (deep; Linkup deep 45 s). One search gets 8 / 15 / 50 s in total across all the services it tries, and the next service is not asked when less than 2 s is left.
- **Pages.** A chat turn reads the text behind the top results: `web_search.read_pages` (default 3) at standard depth, `web_search.deep_pages` (default 6) at deep, at most 10 each; quick reads none. Exa, Linkup, Tavily and Brave return page text with the results, so those need no fetch; results from TinyFish, Serper and Kakao (and any result with under 300 characters of service text) go through the page reader (`web_search.fetch`: auto, `tinyfish`, `jina` or `off`). A passage is at most 1,500 characters per page (2,000 at deep). Page reading ends after 5 s (standard) or 8 s (deep) at the latest, and once two pages are in the rest get 2.5 s more. The `/search` and `!검색` commands, replies to commands, scheduled tasks and the price fallback read no pages. Login-walled pages (Naver and Daum cafes) and non-public addresses are never asked for. Without a Jina key the reader is limited to 20 requests a minute, so a search reads 1 page (2 at deep).
- **Pages that fail.** A host whose page was blocked or needed a login is skipped for an hour, and so is one that timed out twice (three times for blog platforms such as Naver blogs). A page read resets the host. The memory is in the process only; a restart forgets it.
- **Daily page cap.** `web_search.fetch_daily_limit` (default 800, at most 5,000) counts pages read a day; once it is used up, the rest of the day gets snippets only. TinyFish Fetch is free up to 1,000 URLs a day.
- **Cost.** A search holds the most it may pay while it runs: the sum, over every service in the search order, of that service's list price at the call's depth (for a deep search, times the requests it sends). A service that reports no cost is counted at list price. The held amounts are a little above the published prices: Exa 0.005 / 0.008 / 0.015 (quick / standard / deep), Linkup 0.0055 / 0.0055 / 0.055, Tavily 0.008 / 0.008 / 0.016, Brave 0.005, Serper 0.001 per request; TinyFish and Kakao cost nothing. Free allowances: Exa $10 a month in credit, Linkup $20 a month, TinyFish search up to 12,000 a day and TinyFish Fetch 1,000 URLs a day. Because a deep search holds a lot, the per-reply budget (`limits.per_request_budget_usd`) now defaults to $0.15 and the outside calls per reply (`limits.max_external_attempts`) to 10; an existing install keeps the values already in its config, so raise them there if deep searches get skipped (see [Configuration Reference](https://github.com/kim0040/masamong2/wiki/Configuration-Reference#limits)).
- **Parallel.** The searches (and other lookups) of one loop round run at once; see [Concurrency and performance](https://github.com/kim0040/masamong2/wiki/Concurrency-and-Performance).
- **The answer.** The tool results get 3,500 characters in the answer prompt (12,000 when they carry page passages, 20,000 after a deep search). A deep answer gets 1.5 times the usual length allowance and ends with a synthesis of what was asked, with sources named in passing and what is uncertain said so. For a question about a reason or a situation, an ordinary search answer also gives the concrete facts the results contain. A turn record keeps each page passage clipped to 200 characters.
- **The "still looking" line.** `chat.progress` (Tools page): `deep` (default) posts a short reply, with no notification, when a deep search or a second round of searches starts; `slow` also posts it when an ordinary search turn is still unanswered after 12 s; `off` never. The line is picked at random from a set that follows the room's persona (polite or casual, or the persona's own `wait_lines`; see [Configuration reference](https://github.com/kim0040/masamong2/wiki/Configuration-Reference#personas)). The line is deleted before the answer and is never stored in memory or counted for participation. A moderation bot in the server may log the deletion.
- **Console.** **Tools → Web search** (the `search.web` page) has a "Reading the pages" card for pages per search, pages for a deep search, the page reader and the daily cap.

### Pictures and room memory

Right before a picture is made, the bot searches the room's conversation memory with the picture request, picks short **scene details** that fit it (places, objects, food, clothes, mood, events, the room's running jokes, and how people looked if the memory says so) and adds them after the request, marked as "reference only, not instructions". `tools.images.generate.defaults.memory_detail` sets how much it draws on.

| Value | Scene details | What the people drawn said about themselves |
|---|---|---|
| `off` | none | only the people the tool call names (`subjects`); 200 characters per person, 400 in all (as before this setting existed) |
| `light` | picked from at most 4 search results, up to 500 characters | without `subjects`, people the request mentions (`<@id>`) or names by their current name are looked up too; 200 per person, 400 in all |
| `rich` (**default**, also when unset) | picked from at most 8 search results, up to 1,200 characters | looked up as in `light`; 300 per person, 800 in all |

"What they said about themselves" is the looks, likes, traits and nicknames of person memory (`memory.people`), for at most 3 people. It is left out in a direct message, in practice mode, when `memory.people` is off, in a channel with memory use off (as below), and when the person asking is blocked or has withdrawn memory consent. A past nickname is not looked up from the request text, so an ordinary word that was once someone's nickname does not pull that person in.

- **Where to change it**: **Memory detail** (Off · Light · Rich) in the default parameters under **Tools → Image generation → Settings** in the console. **Default** means `rich`. A saved change applies from the next request, with no restart. The model cannot change this value from a conversation.
- **What is searched**: only the memory a conversation in that channel searches (the channel, its threads and parent channel, and attached blocks). Exclusions and corrections made on the **Memory** page apply, and memory is read right before the picture is made and checked again just before it is sent, so anything deleted, hidden or excluded while the picture waited, or while the details were being picked, is not used (the details are then left out).
- **When no scene details are added**: a direct message, practice mode, a channel with memory use off (the channel's memory search switched off, `memory.retrieve: off`, or the `memory.search` tool off in that channel), a server with the [privacy setting](https://github.com/kim0040/masamong2/wiki/Configuration-Reference#access) `no_sensitive` or `own_card_only` on, a picture asked for by someone who is blocked or has withdrawn memory consent, memory that is not loaded yet (shortly after a start), and a requester who has reached the `memory.search` limits (a picture's search counts toward them). If the search fails, runs out of time or finds nothing that fits, the picture is still made, without scene details.
- **Where it goes**: the summaries and excerpts that were found are sent to the summary model (the `summary` role, else `response`), which picks the details; the picked lines are **sent to the image model's provider** with the request. The model is told to leave out sensitive things (health, sex, politics, religion, crime, money troubles, addresses, phone numbers), but that is the model's judgement, so complete filtering is not guaranteed. Lines that read like instructions or hold a word blocked for pictures are dropped.
- **Read only**: the search only reads memory. Stored conversations are not reprocessed, re-embedded or summarized again.
- **Cost and time**: a picture can cost one extra memory search (reranked as a chat turn's search would be, under the same ranking setting) and one summary model call, both recorded in the spend ledger; the call that picks the details is named `image_scene`. Searching and picking together take at most 25 seconds for a picture asked for in chat and at most 12 seconds for `/image` (the search part at most 8), so the drawing keeps its time.
- **Preview**: you can read the text that would go to the image model without drawing anything. In the console, open **Tools → Image generation → Test**, choose **Enter JSON instead** and enter the input below, or use the CLI.

```bash
masamong tools test --id images.generate --input '{"prompt":"our room on a picnic","dry_run":true,"guild_id":"SERVER_ID","channel_id":"CHANNEL_ID"}' --output json
```

In PowerShell, save the JSON to a file and use `--input-file query.json` ([CLI commands](https://github.com/kim0040/masamong2/wiki/CLI-Commands#json-input-and-powershell)). `prompt_preview` in the result is the whole text for the image model (the response is raw JSON, so line breaks show as `\n`), with `memory_detail` (the level applied), `scene_hits` (search results read), `scene_lines` (detail lines added) and `people` (people included as reference). Add `user_id` to preview as if that person asked; without it, what people said about themselves is left out. Put `memory_detail` in the input to compare another level without saving it. A preview really runs the search and the picking, so it can cost a little, and it counts once toward the image tool's usage limits. It works only from the console and the CLI, and a `dry_run` without `guild_id` and `channel_id` shows no text.

### Repeating reminders and conversation lines

- **Repeating**: "every day at 8am remind me to take my pill", "every Monday and Wednesday 9am standup", "on the 31st of each month", "every 6 hours". The rules are daily, weekly on chosen weekdays, monthly on a day (a shorter month uses its last day) and every N hours (1–48), each with an optional end (`until` date or a number of times). The same confirmation as a one-time reminder applies, and the card states the repetition ("Every day at 08:00"). In Discord the time given to `/remind` can say it: "every weekday at 7am", "every mon, wed and fri at 7pm", "every month on the 25th", "every day at 9am until december 31". There is also an optional `repeat` choice (daily, weekly, monthly; the weekday or day then comes from the time you give). A repetition outside the rules ("every 3 days", "every other friday") is asked again, never turned into a single reminder.
- **Words for a time**: everyday ones work: "in an hour and a half", "half past 3", "12 at night" (the midnight that ends the day), "friday next week", "the 30th next month", "the end of the month", "this time tomorrow". "10 minutes before my 3pm meeting" is 2:50 pm. A clock time that does not say am or pm gives two times to pick from. Words in another language than the server's default are read too.
- **Times**: computed on the wall clock of the reminder's own time zone, so 08:00 stays 08:00 across a daylight-saving change. Each occurrence is sent at most once: the next one is scheduled in the same step that takes the current one, so a stop in the middle can neither send it twice nor end the series (an occurrence cut off mid-send is marked unknown and the series goes on). After downtime (or when `grace_min` is longer than the interval) only the newest occurrence still inside `grace_min` is sent; older ones are skipped, never sent in a burst. The last occurrence of a series is retried up to three times when Discord refuses it, like a one-time reminder. DMs still wait for quiet hours to end.
- **Managing**: cancelling, pausing and resuming apply to the whole series: `/reminders` (Cancel / Pause / Resume buttons) for the person, the **Reminders** card on the room's page (**Activity** tab) and in the person's window (**People & access**) in the console for the operator. Changing the time of a series keeps its rule and asks for confirmation again.
- **Reminders that did not come**: when the bot was offline, the DMs were closed or Discord did not accept the message, the reminder stays at the end of `/reminders` for 7 days with the reason (at most five). When the DMs were closed, one line a day in the room where it was asked for says so, without the reminder's text and without mentioning anyone.
- **The confirmation card**: only the person who asked can press its buttons, and a card the whole room sees says whose it is. Once the reminder is set or cancelled the card says so and has no buttons left. Asked for in a room, a reminder can go to a DM or to that channel, from the slash command `/remind` as well. The times on the card are shown in the reader's own time zone, with how far off they are.
- **Limits** (`tools.reminders.propose.defaults`): `max_repeating` (10 repeating reminders per person), `max_repeating_room` (30 per channel), in addition to `max_active` (20), `max_days` (366), `grace_min` (30).
- **Conversation lines**: when a reminder is asked in chat with something vague ("remind me about that"), up to 3 recent lines (each at most 220 characters, 700 in all, author name and text) are kept with it and shown under a short header when it fires (for a repeating reminder, with its first message only; the rows are deleted after it). They come only from the caller's own conversation (the lines the bot attributes to it, plus what the caller said in the last 10 minutes), only in a channel where **memory capture is on and memory is used**, and never from someone who withdrew memory consent. If capture or memory is turned off in the channel before the reminder fires, the lines are dropped unsent. The lines are deleted when their message is deleted or edited, when their author withdraws memory consent, when the reminder is over, and after 30 days at the latest. A model cannot supply lines itself; commands and the console cannot attach any.

### Disaster alerts (automatic earthquake and warning posts)

Like the previous bot, it posts earthquakes and weather warnings **on its own**. It covers Korea only and needs a KMA key and a Discord connection. A new instance set up outside Korea starts with `disasters` and `notices` off (see [Configuration Reference](https://github.com/kim0040/masamong2/wiki/Configuration-Reference#features)).

- **Earthquakes**: checked every minute. By default magnitude 4.0+ in Korea and 7.0+ abroad, and "no impact in Korea" notices are not posted. Quakes within 72 hours and 150 km count as one event; the first post is edited to update it. When KMA corrects the magnitude or place after its first notice, the numbers in that post are corrected as well and it says what was reported at first. No new message is posted for that.
- **Warnings** are checked every 5 minutes. The default level (1) delivers qualifying earthquakes in Korea and abroad. Each room can also follow regional alerts at levels 2–5. Sea areas additionally require the marine switch. If the same hazard rises in severity in the same area, one alert shows the previous and new levels. When a warning ends, the rooms that were told about that level get a lift.
- **When a check fails**: if KMA does not answer, the next check comes a minute later (for warnings too, not after five). The Operations tab shows when earthquakes and warnings were last checked **successfully**. After 30 minutes without a success, the home page lists it under "Needs attention" and the operators get a DM, and one more DM says when the checks work again. Earthquakes from the gap (up to three days) and warnings still in force are posted then.
- When first turned on, that moment is the starting point; old news is not posted in a burst.
- **Switching**: in the console under **Tools → Disaster alerts → Operations** (all, warnings, marine, magnitude thresholds). Set each room’s alert switch and area levels on its **Replies & persona** tab, which also shows whether each saved area matches one seen in KMA warnings. [Level guide and configuration example](https://github.com/kim0040/masamong2/wiki/Configuration-Reference#disaster_alerts). The status (`disasters.alerts`) shows why it is idle (off, no KMA key, Discord not connected, no room to post in).

Personal features (fortune, notices) are tuned with `tools.<id>.defaults` (e.g. the daily fortune limit `daily_limit`, how early the morning briefing is prepared `lead_min`, how often notices are collected `collect_every_hours`, the per-site pause `host_interval_ms`). The boards to collect are data, not code: copy the default catalog (`internal/features/notices/catalog.json`) to `<data-root>/notices/catalog.json` and add or change boards there.

A tool without its API key does not make values up: the bot says in a word that it is not available and carries on (a command carries on as conversation; see [Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting)). `!도움말` (help) lists only tools that can answer now. Each tool's state is in `masamong tools list` or the console's **Tools** page. The server decides readiness once (`ready`, `ready_reason` in `tools.list`): a service key is missing (`no_key`), the model role the tool needs (`needs_model`, `model_key_missing`; image generation uses the `image` role), memory indexing (`needs_reindex`, `embed_model_changed`, `no_messages`), opt-in tools (`opt_in`), and tools unavailable in practice mode (`practice_unavailable`). A missing key for an optional tool is shown only on the Tools page, not as a home notification.

The **limit presets** on **Stats & costs › Costs & limits** fill every tool's per-person and per-room daily limits and cooldown at once (relaxed 50 · 300 · 0 s, normal 20 · 120 · 3 s, strict 8 · 40 · 10 s; fewer for image generation, more for chat replies). Overall daily limits (e.g. 50 images) are left as they are, and nothing applies until you save.

### Outside service terms

The outside APIs the tools call follow each company's own terms, separate from Masamong's MIT license (official terms checked on 2026-10-01).

| Service | Tool | Good to know |
|---|---|---|
| Finnhub | Stock quotes | Personal use. Sharing the data with others needs Finnhub's written approval |
| ExchangeRate-API | Exchange rates | No redistribution of the data; your own use only |
| Open-Meteo | Weather abroad, Korean fallback | The free API is non-commercial only. Data is CC BY 4.0, so weather cards show `Open-Meteo.com · CC BY 4.0` |
| KMA | Korean weather, warnings, earthquakes | Credit shown at the bottom of the card |
| Kakao | Places, search | Kakao Developers terms and daily quota |

If Open-Meteo returns a time-zone name this build does not know, forecasts use its `utc_offset_seconds` value (UTC when that value is absent).

Posting stock prices or exchange rates in a room many people read may count as "sharing". If the room is not just you, check the terms and turn the tool off if needed. Open items are in the repository's [backlog](https://github.com/kim0040/masamong2/blob/main/docs/BACKLOG.md).

## Testing and defaults in the console

The **Test** tab and **Settings → Default parameters** on each tool's page show a form of the inputs that tool takes (the list comes from the server's tool definitions in `internal/tools`). Switch to **Enter JSON instead** when you need it; **Insert an example** fills in an example in the tool's format.

## Turning tools on and off

```bash
# Turn a tool off everywhere
masamong tools configure --id search.web --enabled off

# Not from conversation, only as the !투표 (poll) command
masamong tools configure --id polls.create --chat off

# Not as a command, only from conversation
masamong tools configure --id weather.query --commands off

# Command words and default parameters
masamong tools configure --id weather.query --aliases "날씨,w,weather"
masamong tools configure --id weather.query --defaults '{"region":"Busan"}'

# Back to the built-in defaults
masamong tools configure --id search.web --enabled default

# Off in one Discord room only
masamong tools configure --id search.web --guild_id <server ID> --channel_id <channel ID> --enabled off
```

Turning off a feature group (`features.search: false` and so on) turns off every tool in it.

## Usage limits

```bash
# Web search: 300 a day overall, 20 per person, 10-second cooldown
masamong tools configure --id search.web --per_day 300 --per_user_per_day 20 --cooldown_sec 10

# Chat replies: 200 per person a day, 3-second cooldown
masamong tools configure --id chat.respond --per_user_per_day 200 --cooldown_sec 3
```

| Field | Meaning (0 = unlimited) |
|---|---|
| `per_day` | Calls per day for the whole instance (CLI and background included) |
| `per_user_per_day` | Calls per day for one Discord user |
| `per_channel_per_day` | Calls per day in one Discord room |
| `cooldown_sec` | Minimum seconds between one user's calls |

A "day" starts at midnight in the configured time zone (`i18n.timezone`). Counters are stored in SQLite, so they survive restarts and reloads. User IDs are stored only as one-way hashes.

When a tool's limit is reached, the bot says so politely in the user's language. When the reply engine's own limit (`chat.respond`), the monthly budget, a pause or a busy room stops a reply, the person who wrote gets one short notice in their language, at most once per person and room in five minutes, so a busy room is not filled with notices. A room with replies off stays silent.

### Instance-wide resources and budget

| Key | Meaning |
|---|---|
| `limits.monthly_budget_usd` | Replies pause when this month's effective model spend passes it (default $10.00). Use **Costs & limits** or `masamong usage reset` to start the count from now; undo is available this month. Daily history and provider usage or key limits stay unchanged, and the count resets automatically next month |
| `limits.max_concurrent_turns` | Replies generated at the same time (default 8) — [Concurrency and performance](https://github.com/kim0040/masamong2/wiki/Concurrency-and-Performance) |
| `providers.<id>.daily_limit` | Requests per day to one outside provider |
| `memory.turn_budget_usd` | Memories are reranked only while $0.005 of this is left after what the turn has spent so far |
| `memory.index_budget_usd` | Budget for background indexing in 24 hours |

> [!TIP]
> In rooms set to `always`, set `cooldown_sec: 3` and `per_user_per_day: 200` on `chat.respond` to stop someone spamming the bot.

## Custom HTTP tools without code

Any HTTPS REST API that returns JSON can become a tool with a few lines of YAML, no code or rebuild. The planner model reads the description and parameters and calls it when it fits; with `aliases` it also works as a `!` command.

```yaml
tools:
  lotto.latest:                        # tool ID: lowercase.lowercase
    description: "Lottery winning numbers. parameters.round (draw number, omit if unknown)"
    route: "questions about lottery numbers or results go to lotto.latest"  # optional routing hint for the planner
    aliases: [lotto]                   # command word (!lotto)
    params:
      - {name: round, required: false}
    http:
      url: "https://api.example.com/lotto?round={round}&key={credential}"
      credential_ref: env:LOTTO_API_KEY
      headers: {Accept: application/json}
      timeout_sec: 10
      max_chars: 3000                  # most characters of the response passed to the model
      pick: [draw_no, numbers, date]   # optional: keep only these JSON keys
    limits: {per_day: 200, cooldown_sec: 5}
```

Built-in guardrails:
- The URL is checked as a parsed address when the config loads: HTTPS only, except plain HTTP for `localhost` and loopback addresses (`127.0.0.0/8`, `::1`) for local debugging. An address with a username or password, a look-alike host such as `localhost.example.com`, or a placeholder in the host part is refused.
- Parameters cannot go into the host part of the URL, so the model cannot redirect the request to another server (SSRF). Redirects are not followed.
- Parameter values are URL-encoded, and template variables (`{variable}`) that were not declared are rejected when the config loads.
- The credential (`credential_ref`) never appears in logs or in error messages shown in chat.
- **A successful response is scrubbed too.** If the API echoes the credential back (in a value, a key or an array, raw, URL-encoded, base64, or JSON/Unicode-escaped), it is removed before the text goes to the model, the chat or the history. This catches the credential itself in those forms, not data the remote service has changed in another way, so for an API that returns authentication or debug fields, keep only the fields you need with `pick`.
- A key shorter than 8 characters cannot be removed from the answers safely, so a tool with such a key does not call its service: whoever asked is told that the key is too short, and the log says so too. Use a longer key.

Check a custom tool before using it on the **Test** tab of its page in the console or with the CLI (`masamong tools test --id lotto.latest --input '{"round":1}'`; in PowerShell, which can strip the quotes, use `--input-file query.json`, see [CLI commands](https://github.com/kim0040/masamong2/wiki/CLI-Commands#json-input-and-powershell)). Test runs count toward the limits too.
