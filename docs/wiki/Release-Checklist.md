# Release checklist

[한국어](https://github.com/kim0040/masamong2/wiki/릴리스-체크리스트) | **English**

The steps before handing a new version to people, split into what automated checks can confirm and what only a real environment shows.

## 1. Automated checks

| Check | How | Passes when |
|---|---|---|
| Tests and static analysis | `CI=true go test ./... -count=1`, `go vet ./...` | All pass |
| Console | `make ui`, then `git status` shows no change in `ui/dist` or `locales/ui`; `npm run check -- --fail-on-warnings` | Zero warnings |
| Windows | The `windows` job of `ci` (`go vet`, Go tests, console build, Python suites) on the release commit, and the release workflow's Windows smoke test: it checks the ZIP against `SHA256SUMS` and runs setup, start, `status`, `doctor` (the time zone must load with Go and host zone files hidden) and `stop` | Green |
| Full CI | GitHub **Actions → ci → Run workflow** (concurrency checks, 45-second load, every release target, licenses) | Green |
| Long load test | **Actions → soak → Run workflow** (45 minutes by default) | `-strict` PASS: no goroutine or file leaks, under 1% errors, database integrity ok |
| Search parity | Only for releases that change search: section 2 of the [memory operations document](https://github.com/kim0040/masamong2/blob/main/docs/memory-operations.md) (Korean) | Evidence, excerpts and dates match |

Ordinary pushes to `main` run only the quick checks ([Development guide](https://github.com/kim0040/masamong2/wiki/Development-Guide)). The full checks also run on release tags, but running them by hand before tagging saves re-tagging.

If GitHub Actions cannot run, do the same items locally. Instead of the full CI, run per-package `CI=true go test -count=1 -p 1`, a narrowed `go test -race`, the cross-builds of every release target (`scripts/release.sh`), a build without the web UI (`go build -tags noweb ./cmd/...`) and the license audit (`python3 scripts/license_audit.py`). Run the long load test with the same settings as the `soak` workflow, `GOMAXPROCS=1 go run ./tools/loadtest -seed 20000 -duration 45m -rate 6 -dims 1024 -sample 30s -config-every 60s -strict -report soak.md`, and check the Windows items on a Windows computer. Publishing a release by hand is described in the release section of the [Development guide](https://github.com/kim0040/masamong2/wiki/Development-Guide).

## 2. A week in a real environment

Automated checks use a fake Discord and fake models. Problems that only real Discord, real model keys and real conversation reveal need a few days with a **test bot**. Using the same token as your running bot makes both answer, so always create a separate one.

### Setup

1. Create a test application and bot in the Discord Developer Portal and turn on **Message Content Intent**.
2. Start an isolated test instance with `./start-test.command --reset` (data in `~/.masamong-try`). On Windows: `powershell -ExecutionPolicy Bypass -File .\start-test.ps1 -Reset` (data in `%USERPROFILE%\.masamong-try`).
3. In setup, enter an OpenRouter key and the test bot's token; the console checks the key for real right away.
4. Invite the bot to a test server, approve it under **Servers & rooms → Servers**, and turn on replies and memory collection in the rooms you will use.
5. Add your Discord ID as an operator under **People & access**, and check that **Operator alerts → Send a test alert** arrives as a DM.
6. Set a small monthly budget (e.g. $5) under **Stats & costs → Costs & limits**.

### Every day (5 minutes)

- Home notifications and operator DMs: anything new?
- **Conversations**: error and no-reply rates. Is every no-reply explained (no mention, limit, pause, …)?
- **Stats & costs**: is the daily cost in the expected range?
- **Logs & diagnostics → Uptime**: any crashes, and why?

### Things to try on purpose

| Test | How | Expected |
|---|---|---|
| Crash | `kill -9 <service PID>` (`pid` in `masamong status`; Windows: `Stop-Process -Id <PID> -Force`) | Back up in 1–2 seconds; "crash" in uptime history; operator DM |
| Network loss | Turn Wi-Fi off for 1–2 minutes | Discord reconnects; **catching up missed messages** fetches what was said meanwhile |
| Rejected key | Save a wrong key on purpose under Connections | "Key rejected" and an operator DM; the bot does not answer |
| Backup | Maintenance: back up → verify → restore preview | Verification passes; the preview compares revisions |
| Reboot | Turn on start at login and restart the computer | After login the service and bot work again |
| Stop | Console **Stop service** | The console switches to the stopped screen and the test window closes |
| Update on Windows | **Maintenance → Update now** (or `install.ps1`) on a Windows machine whose service and tray icon are running, twice in a row | The tray icon and service are replaced without a "file in use" error, both updates succeed, and `masamong doctor` reports the new version |
| Interrupted update or restore | Kill the service in the middle of a restore or update on a scratch instance, then start it again | The next start finishes or undoes it by itself; if not, the recovery page appears and the steps in [Troubleshooting](https://github.com/kim0040/masamong2/wiki/Troubleshooting#the-console-shows-recovery-required-maintenance-mode) settle it |

### Reply quality baseline

Ask 50+ questions people would really ask in the **Answer lab** and mark each reply good or bad. Then press **Run evaluation** once to keep a baseline. For later releases that change search or models, run the same evaluation and compare whether evidence marked good is still found (retention) and whether the bad ones got fixed.

### Pass criteria (example)

- Under 1% of conversations end in an error, and every no-reply is explained
- No crashes, or if there were, automatic recovery and alerts were confirmed
- Every problem in the notification list also arrived as an operator DM
- Daily cost within the budget

### Installing on real systems

Before a release, on computers that have no Masamong yet (the update row: on one that has the previous version). Run the install lines as a normal user.

| Check | How | Expected |
|---|---|---|
| One line on Windows | Paste the line from [Installation](https://github.com/kim0040/masamong2/wiki/Installation#quick-install) into PowerShell | Installs without administrator rights, the setup page opens, `masamong open` works in the same window |
| One line on a Mac | The same in Terminal | The setup page opens; `~/.local/bin/masamong open` works in the same window |
| One line on a Linux desktop | The same in a terminal | The setup page opens; Masamong is in the applications menu |
| One line on a server | Over SSH: the line, `start`, `autostart on`; log out; then `masamong connect` from another computer | The bot is still running, and the console of the server opens, signed in |
| The ZIP with a double-click | Download the Windows ZIP with a browser, Extract All, double-click **Install Masamong** | Windows may ask first (**Run**, or **More info** and then **Run anyway**). Then it installs and the setup page opens |
| Start menu entry and small Mac app | Click each | The console opens, signed in |
| Restart and login | Turn on start at login, restart the computer, log in | The bot is back and no window stays open |
| Update with the line | Run the install line over the previous version while the bot runs | The bot comes back with the new version; settings and memory are there |
| Removal | Run the removal line from [Installation](https://github.com/kim0040/masamong2/wiki/Installation#remove-masamong-completely) | Programs, menu entry or app and PATH entry are gone; the data folder stays and the script says where it is |

## 3. Tag and release

1. Pick the version (`vMAJOR.MINOR.PATCH`). A change that migrates settings or data by itself bumps at least MINOR; one that needs a manual migration bumps MAJOR.
2. **Draft, read, edit, commit the release notes on `dev`, before tagging.** `make release-notes VERSION=vX.Y.Z` (with `ANTHROPIC_API_KEY` in the environment; `SINCE=vA.B.C` overrides the previous tag) sends the commits since the previous tag to the Anthropic API and writes `release-notes/vX.Y.Z.json` and `release-notes/vX.Y.Z.md`. Without a key, or when the call fails, it writes a draft of `TODO:` lines and exits non-zero. Then:
   - Read the JSON against the commits. `user` is what people feel in Discord (new features, fixed problems); `operator` is install, console, settings and internals. Items are short plain sentences, ko and en are required, and nothing names a person, server or ID.
   - Edit it by hand where it is wrong or unclear, then run `go test ./internal/relnotes ./tools/relnotes`. Unedited `TODO:` lines fail the test. After editing the JSON, `go run ./tools/relnotes --version vX.Y.Z --render --force` rewrites the Markdown from it.
   - Mention that releases are not signed yet and link the first-launch warning help in [Installation](https://github.com/kim0040/masamong2/wiki/Installation) in an operator item when it still applies.
   - Commit both files. The JSON is embedded in the binary, so every build knows the notes of every version up to its own.
3. Fast-forward `dev` into `main` (`git checkout main && git merge --ff-only dev && git push origin main`). Tags go only on `main`.
4. `git tag vX.Y.Z && git push origin vX.Y.Z` → the `release` workflow runs the full checks, builds every target, writes `SHA256SUMS`, simulates installs and creates the GitHub Release with `release-notes/vX.Y.Z.md` as its text and `release-notes/vX.Y.Z.json` attached as `release-notes.json`. A tag without that file gets GitHub's generated notes instead, so do not skip step 2.

## 4. Upgrading the real instance, and going back

1. **Back up first**: Maintenance → Backups (or `masamong backup create`) → verify.
2. **Maintenance → Update now** (or run the new version's install script → `masamong restart`) → `masamong doctor`.
3. Check there are no new notifications on Home and that the bot answers in a test room.
4. After the install script, wait until the backup list shows the backup of kind *New version*. The new version makes it while it runs, and the upgrade is not finished before that.

The database only migrates forward at start (there is no reverse conversion). To go back, reinstall the previous version and restore the **backup made before upgrading**. Conversation from the meantime is fetched again by Discord **catching up missed messages**, up to the last 7 days.

**Going back to v1.1.x**: restoring the backup is all it takes. To open the current database with the older version instead, empty the conversation context first. Replies from later versions point at the turns they read with links only, and v1.1.x does not follow links, so a withdrawal of consent would leave the replies built on what the person said. The steps are in the [maintainer guide §4](https://github.com/kim0040/masamong2/blob/main/docs/MAINTAINING.md).

## 5. Current limits

| Item | Status |
|---|---|
| Code signing and notarization | Not done (on hold by the operator); first-launch warning help instead |
| New version notice, update from the console | Built. On 2026-12-24 an empty Debian 13 with v1.11.1 found v1.12.2 on GitHub and updated itself with the action behind **Update now**: checked, backed up, installed and restarted. Before that against a local fake release server (2026-10-02). Not tried: the same on Windows and macOS |
| Human-reviewed evaluation set | The tooling exists (lab verdicts → evaluation run); no reviewed questions yet |
| Installing on real machines | Tried on 2026-12-24 on the way a newcomer goes, with v1.12.2 installed first and v1.13.0 on top. Windows Server 2025 (GitHub's machine): the install line, the ZIP with a double-click on Install Masamong and Windows' question before it, an update while two bots run, the Start menu entry, a backup, the complete removal. macOS (GitHub's machine): the same with the archive and the app in Applications. Empty Debian 13 (with and without polkit) and Ubuntu 24.04: the README's lines for a server, a restart of the computer, `masamong connect` from another one, restoring a backup, the removal. Empty Fedora and Alpine: the install line and the removal. Not tried: a home computer where SmartScreen's large window or an antivirus program steps in, and Windows on ARM |
| Discord | Running on real servers around the clock since 2026-10-13, which covers the everyday paths. Failure paths such as gateway resume and startup retry are covered only by tests with an injected session. [Backlog](https://github.com/kim0040/masamong2/blob/main/docs/BACKLOG.md) item 1 lists what to check with a test bot |
| Weather, market and search tools | Open-Meteo (weather) and Jina Reader (link reading) checked with real calls. KMA, Finnhub, ExchangeRate-API, Linkup and Kakao (search, places) checked with real keys in the 2026-10-01 usage scenarios (`TestLiveScenarios`, 52 scenarios). On 2026-10-15 Linkup, Exa, Kakao and TinyFish were called with real keys in every search depth and the news topic (scheduled news task included, `TestLiveScheduledTask`). Tavily, Serper and Brave tested against their documented response formats only |
| Gemini and OpenAI | Gemini checked end to end with a real key (recommended models, indexing, search, replies, tool planning, pictures): `MASAMONG_LIVE_GEMINI_KEY_FILE=… go test ./internal/application -run TestLiveGemini`. OpenAI tested against the official format only |
