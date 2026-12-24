<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte'
  import { brand } from 'virtual:brand'
  import { useTitle } from '../lib/title.svelte'
  import { fly } from 'svelte/transition'
  import { focusAfter, focusFirstInvalid } from '../lib/focus'
  import { barHeight } from '../lib/barheight'
  import { t, i18n, languageLabel } from '../lib/i18n.svelte'
  import { call, session, loadSession, practice, setPractice, canLoadProtectedActions } from '../lib/api.svelte'
  import { saveSecret } from '../lib/secret'
  import { checkBot as askBot, makeInvite as fetchInvite, discordPatches, DISCORD_PORTAL } from '../lib/discord'
  import { navigate, route } from '../lib/router.svelte'
  import { tp } from '../lib/platform'
  import { unfold } from '../lib/unfold'
  import { latest } from '../lib/seqload'
  import { setupKeyStatus } from '../lib/connections'
  import { roomChoices, stillBlocked, onlyConnecting, namesWith, goesOnAt } from '../lib/setup'
  import { gateText, type Gate } from '../lib/whygates'
  import { roomWords } from '../lib/rooms.svelte'
  import { dateIn, usd, ms } from '../lib/format'
  import { prefs, setPrefs, loadPrefs, motionAllowed } from '../lib/prefs.svelte'
  import { cfg, loadConfig, patchConfig } from '../lib/config.svelte'
  import { startOverview } from '../lib/overview.svelte'
  import { guide, type GuidePage } from '../lib/guide'
  import { noteLifecycle, onLive } from '../lib/live.svelte'
  import Button from '../components/Button.svelte'
  import Input from '../components/Input.svelte'
  import Field from '../components/Field.svelte'
  import Select from '../components/Select.svelte'
  import Status from '../components/Status.svelte'
  import CopyButton from '../components/CopyButton.svelte'
  import UseRecommended from '../components/setup/UseRecommended.svelte'
  import InDiscord from '../components/setup/InDiscord.svelte'
  import KeepRunning from '../components/setup/KeepRunning.svelte'
  import * as I from '../lib/icons'

  // First run: what is needed and the bot's language → the AI key → the bot at Discord → the first room → calling the
  // bot there. Every step uses the real Actions, can be skipped, and resumes where it stopped (prefs.tutorial.step).
  const steps = ['welcome', 'model', 'discord', 'room', 'test'] as const
  type Step = (typeof steps)[number]
  const art: Record<string, string> = { welcome: 'setup-data-folder', model: 'setup-model-key', discord: 'setup-discord', room: 'setup-first-room', test: 'setup-test-chat' }
  const guides: Partial<Record<Step, GuidePage>> = { model: 'start', discord: 'discord' }
  let step = $state(Math.min(steps.length - 1, Math.max(0, route.query.get('tour') ? 0 : (prefs.tutorial?.step ?? 0))))
  let dir = $state(1)
  const d = $derived(motionAllowed() ? 1 : 0)
  const cur = $derived(steps[step])

  let instance = $state('masamong')
  // the bot's language: new rooms answer in it with its built-in persona. It starts as the console's
  // language, so a console used in Korean does not create an English bot.
  let botLang = $state(i18n.lang)
  const botLangs = $derived((session.value?.locales?.length ? session.value.locales : ['ko', 'en']).map((l) => ({ value: l, label: languageLabel(l) })))
  let apiKey = $state('')
  let discordToken = $state('')
  // who the token belongs to, read from Discord after it is saved (discord.check stores the bot id)
  let bot = $state<any>(null)
  let botErr = $state('')
  let botReason = $state('')
  // a bot token can be read now (a saved one counts: the field may stay empty)
  let tokenSaved = $state(false)
  let guildId = $state('')
  let channelId = $state('')
  let idErr = $state('')
  // which of the two ID boxes is wrong
  let badID = $state({ guild: false, channel: false })
  let pickErr = $state('')
  // how the room answers now, until somebody picks something else here
  let respondPicked = $state('')
  const savedRoom = $derived(cfg.doc?.guilds?.[guildId.trim()]?.channels?.[channelId.trim()])
  const respond = $derived(respondPicked || savedRoom?.respond || 'mention')
  let testMsg = $state('')
  let busy = $state(false)
  let err = $state('')
  let errKey = $state('') // which failure it was, for the button beside it
  // ready only after a real check of the key (a saved but wrong key is 'invalid', not connected)
  let modelStatus = $state<'unknown' | 'checking' | 'ready' | 'invalid' | 'missing' | 'unverified' | 'verified_unassigned' | 'check_failed'>('unknown')
  let keyProblem = $state('')
  let keyInfo = $state<{ never_paid?: boolean; expires?: string } | null>(null) // OpenRouter says it with the check
  // the forms of a finished step are put away until somebody wants to change what is saved
  let editKey = $state(false)
  let editToken = $state(false)
  // which model host the key is for (the server lists them: OpenRouter, Gemini, OpenAI)
  let hosts = $state<any[]>([])
  let providerRows = $state<any[]>([])
  let modelProviderCaps = $state<any>({})
  let hostId = $state('openrouter')
  let otherHosts = $state(false)
  const host = $derived(hosts.find((h) => h.id === hostId) ?? hosts[0])
  // the step is done when the provider the answer model uses has a working key
  const modelProvider = () => cfg.doc?.models?.response?.provider || host?.id || 'openrouter'
  // A preset (openrouter) and a named account using it (openrouter-backup) are different key targets.
  // Only the server's own host match ties them: a custom endpoint never inherits a commercial preset's key form.
  const responseProvider = $derived(cfg.doc?.models?.response?.provider ?? '')
  const responseHost = $derived(modelProviderCaps[responseProvider]?.host ?? '')
  const keyTarget = $derived(host?.id === responseHost ? responseProvider : (host?.id ?? ''))
  let hostTouched = $state(false)
  let savingKey = $state(false)
  const customResponseAccount = $derived(!!responseProvider && !responseHost)
  const embedReady = $derived(providerRows.some((p: any) => p.id === cfg.doc?.models?.embed?.provider && p.configured))
  // 'unverified': the company shows its models without a key, so only the first answer proves one
  const keyAccepted = $derived(modelStatus === 'ready' || modelStatus === 'verified_unassigned' || modelStatus === 'unverified')
  const usesKey = $derived(!!cfg.doc?.models?.response?.model && responseProvider === keyTarget)
  const needsModels = $derived(modelStatus === 'verified_unassigned' || (modelStatus === 'unverified' && !usesKey))
  // the form is put away while a saved key is looked at and once one is accepted, but never under somebody who uses it
  const keyFormOpen = $derived(editKey || savingKey || !(keyAccepted || modelStatus === 'checking' || modelStatus === 'unknown'))
  const CREDIT = 'https://openrouter.ai/settings/credits'
  const keyChecks = latest()
  const keySaves = latest()
  const botChecks = latest()
  onDestroy(() => {
    keyChecks.cancel()
    keySaves.cancel()
    botChecks.cancel()
    restarting = false
    left = true
  })
  let left = false // the page is gone: what still waits stops
  const pause = (ms: number) => new Promise((done) => setTimeout(done, ms))
  let discordEnabled = $state(false)
  let answer = $state<{ text: string; cost: number; ms: number } | null>(null)
  let called = $state(false) // the bot answered in the room itself
  let invite = $state('')
  let liveChannels = $state<{ id: string; name: string; guild_id: string; type?: string }[]>([])
  let serverNames = $state<Record<string, string>>({})
  let inServers = $state<string[]>([])
  const rooms = $derived(roomChoices(liveChannels, serverNames, roomWords()))
  const roomLabel = $derived(rooms.choices.find((c) => c.value === channelId)?.label ?? `#${channelId}`)
  // The bot connects when the service starts and works with the settings of that moment (restart_needed: they have
  // changed since). The restart is part of the Discord step: the next one lists the rooms Discord names.
  let gateway = $state({ started: false, live: false })
  // live: connected with the settings as they are now. The bot of a token that was replaced is connected too until the
  // restart, and so is the service that is about to end.
  const connectionOf = (o: any) => ({ started: !!o?.gateway, live: !!o?.live && !o?.restart_needed })
  let restartNeeded = $state(false)
  let restarting = $state(false)
  let connectProblem = $state('') // why Discord refused the connection, in words
  const needsRestart = $derived(discordEnabled && tokenSaved && (restartNeeded || !gateway.started))
  const readsRooms = $derived(!!cfg.doc?.discord?.message_content)
  // what still keeps the bot silent in the saved room
  let gates = $state<Gate[]>([])
  let connecting = $state(false)
  // the names it answers to, with the one people see on Discord
  let names = $state('')
  let namesTouched = $state(false)
  $effect(() => {
    if (cfg.loaded && !namesTouched) names = namesWith(cfg.doc?.instance?.bot_names ?? [], cfg.defaults?.instance?.bot_names ?? [], bot?.bot_name ?? '').join(', ')
  })

  const done = $derived<Record<string, boolean>>({
    welcome: !!session.value?.ready,
    model: modelStatus === 'ready' || (modelStatus === 'unverified' && usesKey),
    discord: discordEnabled && !!bot && readsRooms && gateway.live, // Discord answered for the token, and the bot is there and can read
    room: !!savedRoom,
    test: called || !!answer,
  })

  // several things ask again while an answer is on its way: the newest one is drawn, and whoever waits for an
  // older one waits for that
  const refreshes = latest()
  let newest: Promise<void> | undefined
  const refresh = (): Promise<void> => (newest = readState())
  async function readState() {
    if (!canLoadProtectedActions(session.value)) return
    const live = refreshes.start()
    await loadConfig(true)
    const r = await call('providers.list')
    if (!live()) return newest
    if (!r.ok && modelStatus === 'unknown') {
      modelStatus = 'check_failed'
      keyProblem = r.error?.message ?? ''
    }
    hosts = r.output?.hosts ?? []
    providerRows = r.output?.providers ?? []
    modelProviderCaps = r.output?.model_providers ?? {}
    const pid = modelProvider()
    const known = hosts.find((h) => h.id === modelProviderCaps[pid]?.host)
    if (known && !hostTouched) hostId = known.id
    if (known && !hostTouched && !hasKey(pid)) {
      // a key of another company was saved here before, and the models were not changed yet
      const other = hosts.find((h) => hasKey(h.id) && modelProviderCaps[h.id]?.host === h.id)
      if (other) {
        hostId = other.id
        hostTouched = true
      }
    }
    // A refresh never overwrites an active check or a fresh result; only the blank states retry.
    if (r.ok && !savingKey && (modelStatus === 'unknown' || modelStatus === 'missing')) void checkConfiguredKey(shownAccount())
    discordEnabled = !!cfg.doc?.discord?.enabled
    const ch = await call('channels.list')
    if (!live()) return newest
    tokenSaved = !!ch.output?.discord_token
    gateway = connectionOf(ch.output)
    restartNeeded = !!ch.output?.restart_needed
    if (gateway.live) connectProblem = ''
    if (tokenSaved && !bot && !busy) void checkBot()
    liveChannels = ch.output?.channels ?? []
    serverNames = Object.fromEntries((ch.output?.guilds ?? []).map((g: any) => [g.id, g.name]))
    inServers = (ch.output?.guilds ?? []).filter((g: any) => g.live).map((g: any) => g.name)
    if (!guildId) {
      const g = Object.keys(cfg.doc?.guilds ?? {})[0]
      if (g) {
        guildId = g
        channelId = Object.keys(cfg.doc.guilds[g].channels ?? {})[0] ?? ''
      }
    }
  }
  $effect(() => {
    canLoadProtectedActions(session.value) // after signing in; nothing else read on the way loads it again
    untrack(() => void refresh())
  })
  // the bot came online, or was invited to a server: the rooms to pick from changed
  onDestroy(onLive(['discord'], () => void refresh()))

  async function go(to: number) {
    err = errKey = ''
    dir = to > step ? 1 : -1
    step = Math.max(0, Math.min(steps.length - 1, to))
    setPrefs({ tutorial: { ...prefs.tutorial, step } })
    // the button that was pressed is gone with its step: reading and Tab go on at the new one
    await tick()
    document.getElementById('step-title')?.focus()
  }
  const goTo = (s: Step) => go(steps.indexOf(s))
  // where reading and Tab go on when the button that was pressed is gone with what it did
  const onTo = (id: string, pressed: Element | null) => void focusAfter(pressed, id, 'step-title')
  let nav = $state<HTMLElement>()
  $effect(() => {
    if (nav) return barHeight(nav) // the buttons stand over the bottom of the page (lib/barheight.ts)
  })
  // the step may be longer than the window: what went wrong is brought into view
  $effect(() => {
    if (err || gates.length) void tick().then(() => document.querySelector('.form [data-see]')?.scrollIntoView({ block: 'nearest' }))
  })
  // Leaving while the key, the bot or the room is missing keeps the place: Home offers to go on there.
  function leave() {
    const at = goesOnAt(steps, done)
    setPrefs({ tutorial: { ...prefs.tutorial, done: at < 0, step: Math.max(0, at) } })
    startOverview()
    navigate('/')
  }

  async function doWelcome() {
    if (session.value?.ready) return go(1)
    busy = true
    try {
      let timezone = ''
      try {
        timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || ''
      } catch {}
      const r = await call('setup.resume', { instance: instance.trim() || 'masamong', locale: botLang, timezone })
      if (!r.ok) return (err = r.error?.message ?? '')
      await loadSession()
      await loadPrefs()
      await refresh()
      void go(1)
    } finally {
      busy = false
    }
  }
  const responseUses = (id: string) => cfg.doc?.models?.response?.provider === id && !!cfg.doc?.models?.response?.model
  const hasKey = (id: string) => providerRows.some((p: any) => p.id === id && p.configured)
  // whose key the step is about: the company picked here, or the one the answer model uses
  const shownAccount = () => (hostTouched ? keyTarget : modelProvider())
  async function checkConfiguredKey(id: string, tries = 3) {
    if (hasKey(id)) await checkKey(id, tries)
    else modelStatus = 'missing'
  }
  async function showHosts() {
    otherHosts = true
    await tick() // the button is replaced by the choice it opens
    document.getElementById('host')?.focus()
  }
  function changeHost(id: string) {
    hostId = id
    hostTouched = editKey = true
    keyChecks.cancel()
    keySaves.cancel()
    apiKey = ''
    err = errKey = ''
    keyProblem = ''
    keyInfo = null
    void checkConfiguredKey(keyTarget)
  }
  async function checkAgain() {
    onTo('key-state', document.activeElement) // it says that the key is being checked, and then the result
    if (hosts.length) return void checkKey(keyTarget)
    modelStatus = 'unknown'
    await tick()
    const shown = document.getElementById('key-state')
    await refresh()
    onTo('key', shown) // no key is saved: the state is gone, and the form is what comes next
  }
  async function checkKey(id = modelProvider(), tries = 3): Promise<void> {
    const hostAtStart = hostId
    const responseAtStart = responseProvider
    modelStatus = 'checking'
    const live = keyChecks.start()
    const r = await call('providers.test', { id, list_only: true })
    if (!live()) return
    // The key was replaced, or the step is about another company by now: this answer says nothing about what is saved,
    // so that is looked at instead.
    const moved = hostId !== hostAtStart || responseProvider !== responseAtStart
    if (moved || r.error?.code === 'CONFIG_CONFLICT') {
      if (tries > 1) return moved ? checkConfiguredKey(shownAccount(), tries - 1) : checkKey(id, tries - 1)
      modelStatus = 'check_failed'
      keyProblem = ''
      keyInfo = null
      return
    }
    // Only an explicit rejection is an invalid key; a network/format failure is the check, not the key.
    modelStatus = setupKeyStatus(r, responseUses(id))
    keyProblem = r.ok ? '' : (r.error?.message ?? '')
    keyInfo = r.ok ? (r.output?.key_info ?? null) : null
  }
  async function saveKey() {
    const key = apiKey.trim()
    if (!key) {
      err = t('setup.model.key_required')
      return void document.getElementById('key')?.focus()
    }
    if (!host) return
    // Refresh and config reloads can change derived values while the first request is away. The whole
    // save belongs to the host/account/key the operator saw when they pressed the button.
    const chosen = host
    const target = keyTarget
    const pressed = document.activeElement
    busy = savingKey = true
    err = errKey = ''
    const live = keySaves.start()
    const onTarget = () => live() && keyTarget === target
    try {
      // a preset account the instance does not list yet is added first (a new instance lists only
      // OpenRouter). A named account must already exist: guessing or creating it here could write the
      // key to the wrong custom endpoint.
      if (!cfg.doc?.providers?.[target]) {
        if (target !== chosen.id) return (err = t('setup.model.account_missing', { account: target }))
        const a = await call('providers.add', { host: chosen.id })
        if (!a.ok) {
          if (onTarget()) err = a.error?.message ?? t('common.failed')
          return
        }
      }
      if (!onTarget()) return
      // A preset target that already exists must be the preset's own endpoint: an ID collision with a
      // custom host would bind the key (and the automatic proof) to that other origin. The server
      // re-checks this with expect_host; the client names the mistake.
      const expectHost = target === chosen.id ? chosen.id : undefined
      if (expectHost && cfg.doc?.providers?.[target]) {
        const actual = modelProviderCaps[target]?.host ?? ''
        if (actual !== expectHost) {
          err = t('setup.model.host_collision', { account: target })
          return
        }
      }
      const r = await saveSecret({ target: 'provider', id: target, ...(expectHost ? { expect_host: expectHost } : {}) }, key)
      if (!onTarget()) return
      // the typed key stays in the field when saving failed, so it can be sent again
      if (!r.ok) return (err = r.message || t('common.failed'))
      apiKey = ''
      await loadConfig(true)
      if (!onTarget()) return
      // Saving a key never reroutes a model. Ready means exactly two things: the key is proven and the
      // response role already names this account; any other verified key is offered its host's models.
      await checkKey(target)
      if (onTarget() && keyAccepted) editKey = false
      keyInUse()
    } finally {
      busy = savingKey = false
      onTo('key-state', pressed)
    }
  }
  // the roles now use the models of this key
  async function rolesChanged() {
    const pressed = document.activeElement
    await refresh()
    await checkKey(keyTarget)
    keyInUse()
    onTo('key-state', pressed)
  }
  // the bot answers with this key: the company was chosen, and the form can go
  function keyInUse() {
    if (done.model) hostTouched = editKey = false
  }
  async function makeInvite() {
    const pressed = document.activeElement
    const r = await fetchInvite()
    if (r.url) invite = r.url
    else err = r.message
    onTo('invite', pressed)
  }
  // Nobody uses the bot while no room is set: the restart comes by itself then, and by hand for a bot in use.
  const inUse = $derived(Object.values<any>(cfg.doc?.guilds ?? {}).some((g) => Object.keys(g?.channels ?? {}).length))
  // The step needs a token: the one typed here, or one already saved. The switch is turned on only
  // when Discord has not refused the token, and the step counts as done once the bot is online and can read.
  async function saveDiscord() {
    err = errKey = ''
    const typed = discordToken.trim()
    if (!typed && !tokenSaved) {
      err = t('setup.discord.token_required')
      return void document.getElementById('dt')?.focus()
    }
    const pressed = document.activeElement
    busy = true
    try {
      if (typed) {
        const r = await saveSecret({ target: 'discord' }, typed)
        if (!r.ok) return (err = r.message || t('common.failed'))
        discordToken = ''
        tokenSaved = true
      }
      await checkBot()
      if (botReason === 'token_rejected') return
      editToken = false
      if (bot) onTo('bot-state', pressed) // now: a restart takes a while
      await applyDiscord()
    } finally {
      busy = false
      lookIfAsked()
      if (botReason === 'token_rejected') void toToken(pressed)
      else onTo('bot-state', pressed)
    }
  }
  // A refused token is typed again: its field is marked and takes the focus, unless the person has moved on.
  async function toToken(pressed: Element | null) {
    await tick()
    const at = document.activeElement
    if (!at || at === document.body || at === pressed) document.getElementById('dt')?.focus()
  }
  async function applyDiscord() {
    const ops = discordPatches(bot, cfg.doc)
    if (ops.length) {
      const r = await patchConfig(ops, { quiet: true })
      if (!r.ok) return void (err = r.error?.message ?? '')
    }
    await refresh()
    if (needsRestart && !inUse && !practice.on) await restartForDiscord()
  }
  // After a look at the portal: the switch there may be on now. A look that fails leaves what was known. While the
  // bot restarts the wish is kept: whoever comes back from the portal meanwhile does not have to ask twice.
  let askedAgain = $state(false)
  const lookIfAsked = () => askedAgain && !busy && !restarting && !left && void lookAgain()
  async function lookAgain() {
    if (busy || restarting) return void (askedAgain = true)
    askedAgain = false
    const pressed = document.activeElement
    busy = true
    const known = bot
    try {
      await checkBot()
      if (!bot && botReason !== 'token_rejected') bot = known
      if (bot?.message_content_portal) await applyDiscord()
    } finally {
      busy = false
      lookIfAsked()
      onTo('bot-state', pressed)
    }
  }
  async function restartForDiscord() {
    err = connectProblem = ''
    const pressed = document.activeElement
    const r = await call('runtime.restart')
    if (!r.ok) return void (err = r.error?.message ?? t('common.failed'))
    noteLifecycle('restart')
    restarting = true
    restartNeeded = false
    gateway = { started: true, live: false }
    onTo('bot-state', pressed)
    await pause(2500)
    for (let i = 0; restarting && !gateway.live && i < 40; i++) {
      const ch = await call('channels.list')
      if (ch.ok) {
        gateway = connectionOf(ch.output)
        // a refused token or a missing permission does not get better by waiting: the doctor has the sentence
        const f = gateway.live || i % 4 !== 3 ? undefined : (await call('runtime.doctor')).output?.features?.discord
        if (f?.status === 'error') {
          connectProblem = f.reason_text ?? ''
          break
        }
      }
      if (!gateway.live) await pause(1500)
    }
    if (left) return
    await refresh()
    restarting = false
    lookIfAsked()
    if (cur === 'discord' && done.discord && rooms.choices.length) void goTo('room')
  }
  async function checkBot() {
    const live = botChecks.start()
    botErr = ''
    botReason = ''
    const checked = await askBot()
    await loadConfig(true) // the token and the bot's ID were written there
    if (!live()) return // asked again meanwhile: this answer is about the token before
    if (checked.bot && checked.bot.bot_id !== bot?.bot_id) invite = '' // the link was another bot's
    bot = checked.bot
    botReason = checked.reason
    if (checked.message !== undefined) botErr = checked.message
    if (!bot || invite) return
    const { url } = await fetchInvite()
    if (live()) invite = url
  }
  // what was said about the room that was picked before does not hold for another one
  function otherRoom() {
    gates = []
    pickErr = idErr = ''
  }
  async function saveRoom() {
    if (rooms.choices.length && !channelId.trim()) {
      pickErr = t('setup.room.pick_first')
      return void focusFirstInvalid()
    }
    guildId = guildId.trim() // a pasted ID brings its spaces along
    channelId = channelId.trim()
    badID = { guild: !/^\d{5,25}$/.test(guildId), channel: !/^\d{5,25}$/.test(channelId) }
    if (badID.guild || badID.channel) {
      idErr = t('setup.room.ids_invalid')
      await tick() // the boxes are in a part that opens for this
      return void focusFirstInvalid()
    }
    err = errKey = ''
    gates = []
    busy = true
    try {
      const r = await call('channels.configure', { guild_id: guildId, channel_id: channelId, respond })
      if (!r.ok) return (err = r.error?.message ?? '')
      await loadConfig(true)
      respondPicked = '' // saved: it is what the room says now
      const list = names.split(',').map((x) => x.trim()).filter(Boolean)
      if (readsRooms && list.length && list.join() !== (cfg.doc?.instance?.bot_names ?? []).join()) {
        const n = await patchConfig([{ path: ['instance', 'bot_names'], value: list }], { quiet: true })
        if (!n.ok) return (err = n.error?.message ?? '')
      }
      await refresh()
      if (await roomIsOpen()) void goTo('test')
    } finally {
      busy = connecting = false
    }
  }
  // Whether the bot can answer there. Right after a restart it may only be connecting: that is given half a minute.
  async function roomIsOpen(): Promise<boolean> {
    for (let i = 0; !left; i++) {
      const r = await call('channels.why', { guild_id: guildId, channel_id: channelId })
      const now = r.ok ? stillBlocked(r.output.gates) : []
      if (i >= 15 || !onlyConnecting(now)) {
        gates = now
        return !now.length
      }
      connecting = true
      await pause(2000)
    }
    return false
  }
  async function lookAtRoom() {
    busy = true
    try {
      if (await roomIsOpen()) void goTo('test')
    } finally {
      busy = connecting = false
    }
  }
  // the steps where a reason is put right; the others have their own page
  const stepOf: Record<string, Step> = { no_model: 'model', discord_off: 'discord', discord_down: 'discord' }
  async function runTest() {
    if (!testMsg.trim()) return (err = t('lab.message_required'))
    busy = true
    err = errKey = ''
    try {
      const r = await call('chat.respond', { guild_id: guildId || '0', channel_id: channelId || 'setup', message: testMsg.trim(), speaker: t('lab.default_speaker') })
      if (!r.ok) {
        errKey = r.error?.message_key ?? ''
        return (err = r.error?.message ?? '')
      }
      answer = { text: r.output.answer, cost: r.output.cost_usd, ms: r.output.total_ms }
    } finally {
      busy = false
    }
  }
  const aboutKey = new Set(['chat.fail.key', 'chat.fail.no_key', 'chat.fail.no_model', 'chat.fail.model'])
  // Enter in any field of a step does what the step's main button does
  function submitStep(e: SubmitEvent) {
    e.preventDefault()
    if (busy) return
    if (cur === 'welcome') void doWelcome()
    else if (cur === 'model') void saveKey()
    else if (cur === 'discord') void saveDiscord()
    else if (cur === 'room') void saveRoom()
    else if (cur === 'test') void runTest()
  }
  useTitle(() => t(`setup.${cur}.title`))
</script>

<!-- back from the portal, where the switch may have been turned on -->
<svelte:window onfocus={() => { if (cur === 'discord' && bot && !bot.message_content_portal) void lookAgain() }} />

{#snippet failure()}
  {#if err}
    <div class="failure" data-see>
      <p class="err" role="alert">{err}</p>
      {#if errKey === 'chat.fail.credit' && responseHost === 'openrouter'}<Button size="sm" href={CREDIT} target="_blank" rel="noopener" data-native icon={I.ExternalLink}>{t('setup.model.add_credit')}</Button>
      {:else if aboutKey.has(errKey)}<Button size="sm" onclick={() => goTo('model')}>{t('setup.test.to_key')}</Button>{/if}
    </div>
  {/if}
{/snippet}

{#snippet keyState()}
  <div id="key-state" role="status" tabindex="-1"><Status tone={modelStatus === 'ready' ? 'ok' : modelStatus === 'verified_unassigned' || modelStatus === 'unverified' ? 'info' : modelStatus === 'invalid' || modelStatus === 'check_failed' ? 'danger' : modelStatus === 'checking' || modelStatus === 'unknown' ? 'busy' : 'warn'} label={modelStatus === 'ready' ? t('setup.model.connected') : modelStatus === 'invalid' ? t('setup.model.invalid') : modelStatus === 'checking' || modelStatus === 'unknown' ? t('setup.model.checking') : modelStatus === 'unverified' ? t('setup.model.unverified') : modelStatus === 'verified_unassigned' ? t('setup.model.verified') : modelStatus === 'check_failed' ? t('setup.model.check_failed') : t('setup.model.missing')} /></div>
  {#if modelStatus === 'invalid'}<p class="err" role="alert">{t('setup.model.invalid_body')}{#if keyProblem}<br /><span class="xs muted">{keyProblem}</span>{/if}</p>{/if}
  {#if modelStatus === 'check_failed'}<div class="callout warn" role="status"><span class="ic"><I.TriangleAlert size={16} /></span><div class="body"><span>{t('setup.model.check_failed_body')}{#if keyProblem}{' '}<span class="xs muted">{keyProblem}</span>{/if}</span><div><Button size="sm" onclick={checkAgain}>{t('setup.model.check_retry')}</Button></div></div></div>{/if}
  {#if modelStatus === 'unverified'}<p class="small">{t('setup.model.unverified_body')}</p>{/if}
  {#if keyInfo?.never_paid && keyAccepted}
    <div class="callout warn" role="status"><span class="ic"><I.TriangleAlert size={16} /></span><div class="body"><span>{t('setup.model.never_paid')}</span>
      <div class="row wrap"><Button size="sm" href={CREDIT} target="_blank" rel="noopener" data-native icon={I.ExternalLink}>{t('setup.model.add_credit')}</Button><Button size="sm" variant="ghost" icon={I.RotateCcw} onclick={checkAgain}>{t('setup.model.check_retry')}</Button></div></div></div>
  {/if}
  {#if keyInfo?.expires}<p class="small">{t('setup.model.expires', { date: dateIn(keyInfo.expires) })}</p>{/if}
  {#if needsModels}{@render recommended()}{/if}
{/snippet}

{#snippet recommended()}
  {#key keyTarget}<UseRecommended provider={keyTarget} name={host?.name ?? keyTarget} {embedReady} onapplied={rolesChanged} />{/key}
{/snippet}

{#snippet keyForm()}
  {#if otherHosts || hostId !== 'openrouter'}
    <Field id="host" label={t('setup.model.host')} hint={t(`setup.model.host_note.${hostId}`)}>
      {#snippet children({ id, describedby })}<Select {id} value={hostId} aria-describedby={describedby} onchange={(e) => changeHost((e.currentTarget as HTMLSelectElement).value)} options={hosts.map((h) => ({ value: h.id, label: h.name }))} />{/snippet}
    </Field>
  {:else if hosts.length > 1}
    <div class="choice"><p class="small">{t('setup.model.host_note.openrouter')}</p><Button size="sm" variant="ghost" onclick={showHosts}>{t('setup.model.other_host')}</Button></div>
  {/if}
  {#if customResponseAccount && !hostTouched && modelStatus !== 'ready'}
    <div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><div class="body"><span>{t('setup.model.custom_account_body', { account: responseProvider })}</span><div><Button size="sm" href="/connections">{t('setup.model.open_connections')}</Button></div></div></div>
  {:else}
    {#if hostId === 'openrouter'}
      <ol class="how">
        <li>{t('setup.model.how1')} <a href="https://openrouter.ai/" target="_blank" rel="noopener">openrouter.ai</a></li>
        <li>{t('setup.model.how2')} <a href={CREDIT} target="_blank" rel="noopener">{t('setup.model.add_credit')}</a></li>
        <li>{t('setup.model.how3')} <a href={host?.key_url} target="_blank" rel="noopener">{t('setup.model.get_key')}</a></li>
      </ol>
    {/if}
    <Field id="key" label={t('setup.model.key_for', { name: keyTarget !== host?.id ? keyTarget : (host?.name ?? '') })} hint={t('setup.model.key_hint')}>
      {#snippet children({ id, describedby })}<Input {id} type="password" bind:value={apiKey} autocomplete="off" aria-describedby={describedby} placeholder={hostId === 'openrouter' ? 'sk-or-…' : hostId === 'anthropic' ? 'sk-ant-…' : hostId === 'openai' || hostId === 'cometapi' ? 'sk-…' : ''} />{/snippet}
    </Field>
    {#if keyTarget !== host?.id}<p class="xs muted">{t('setup.model.account_key', { account: keyTarget })}</p>{/if}
    <div class="row wrap"><Button type="submit" variant="primary" loading={busy} icon={I.KeyRound}>{t('setup.model.save')}</Button>{#if host?.key_url && hostId !== 'openrouter'}<Button variant="ghost" href={host.key_url} target="_blank" rel="noopener" data-native icon={I.ExternalLink}>{t('setup.model.get_key')}</Button>{/if}</div>
  {/if}
  {@render failure()}
{/snippet}

{#snippet tokenForm()}
  {@const refused = !bot && botReason === 'token_rejected'}
  <Field id="dt" label={t('setup.discord.token')} hint={tokenSaved ? t('setup.discord.token_hint') : undefined} error={refused ? botErr : undefined}>
    {#snippet children({ id, describedby, invalid })}<Input {id} {invalid} type="password" bind:value={discordToken} autocomplete="off" aria-describedby={describedby} />{/snippet}
  </Field>
  <div class="row"><Button type="submit" variant="primary" loading={busy} icon={I.Bot}>{t('setup.discord.save')}</Button></div>
  {#if botErr && !bot && !refused}<p class="err" role="alert">{botErr}</p>{/if}
  {@render failure()}
{/snippet}

{#snippet connection()}
  {#if restarting}<div class="callout" role="status"><span class="ic"><I.RotateCcw size={16} /></span><span>{t('setup.discord.restarting')}</span></div>
  {:else if needsRestart}<div class="callout warn" role="status"><span class="ic"><I.RotateCcw size={16} /></span><div class="body"><span>{t('setup.discord.restart_needed')}</span><div><Button size="sm" variant="primary" onclick={restartForDiscord}>{t('maint.restart_now')}</Button></div></div></div>
  {:else if discordEnabled && !gateway.live}<div class="callout warn" role="status"><span class="ic"><I.TriangleAlert size={16} /></span><div class="body"><span>{connectProblem || t('setup.discord.not_live')}</span><div><Button size="sm" href="/connections">{t('setup.model.open_connections')}</Button></div></div></div>{/if}
{/snippet}

{#snippet inviteLink()}
  {#if invite}<div class="row"><Button id="invite" size="sm" href={invite} target="_blank" rel="noopener" data-native icon={I.ExternalLink}>{t('setup.discord.invite_open')}</Button><CopyButton text={invite} /></div>
  {:else}<div><Button size="sm" icon={I.Link} onclick={makeInvite}>{t('room.invite_make')}</Button></div>{/if}
{/snippet}

{#snippet roomIds()}
  <div class="form-grid">
    <Field id="gid" label={t('setup.room.guild')} hint={t('setup.room.id_hint')} error={badID.guild ? idErr || undefined : undefined}>
      {#snippet children({ id, describedby, invalid })}<Input {id} bind:value={guildId} inputmode="numeric" mono {invalid} oninput={otherRoom} aria-describedby={describedby} />{/snippet}
    </Field>
    <Field id="cid" label={t('setup.room.channel')} error={badID.channel && !badID.guild ? idErr || undefined : undefined}>
      {#snippet children({ id, describedby })}<Input {id} bind:value={channelId} inputmode="numeric" mono invalid={badID.channel && !!idErr} aria-describedby={describedby ?? (badID.channel && idErr ? 'gid-err' : undefined)} oninput={otherRoom} />{/snippet}
    </Field>
  </div>
{/snippet}

<div class="setup">
  <aside class="rail">
    <a class="brand" href="/"><img src="/brand/logo-mark.svg" alt="" width="32" height="32" /><strong>{t('app.name')}</strong></a>
    <p class="muted small lead-in">{t('setup.rail_lead')}</p>
    <ol class="steps">
      {#each steps as s, i}
        <li class:cur={i === step} class:done={done[s]}>
          <button type="button" onclick={() => go(i)} disabled={i > 0 && !session.value?.ready} aria-current={i === step ? 'step' : undefined}>
            <span class="n" aria-hidden="true">{#if done[s]}<I.Check size={14} />{:else}{i + 1}{/if}</span>
            <span>{t(`setup.${s}.nav`)}</span>
            {#if done[s]}<span class="sr-only">{t('common.done')}</span>{/if}
          </button>
        </li>
      {/each}
    </ol>
    {#if session.value?.ready}<Button variant="ghost" size="sm" onclick={leave}>{t('setup.skip_all')}</Button>{/if}
    <div class="practice-cta" class:started={step > 0}>
      <p class="xs muted">{t('setup.practice_hint')}</p>
      <Button size="sm" variant="secondary" icon={I.FlaskConical} onclick={() => setPractice(true)}>{t('practice.enter')}</Button>
    </div>
  </aside>

  <main class="main" id="main" tabindex="-1" aria-label={t(`setup.${cur}.title`)}>
    {#key step}
      <section class="panel" in:fly={{ x: 24 * dir * d, duration: 320 * d, opacity: 0 }} aria-labelledby="step-title">
        <header class="head">
          <img class="art" src={brand(`tutorial/${art[cur]}.webp`)} alt="" width="640" height="400" />
          <p class="kicker">{t('setup.step_of', { n: step + 1, total: steps.length })}</p>
          <h1 id="step-title" tabindex="-1">{t(`setup.${cur}.title`)}</h1>
          <p class="lead">{t(`setup.${cur}.body`)}{#if guides[cur]}{' '}<a href={guide(guides[cur], i18n.lang)} target="_blank" rel="noopener">{t('setup.guide')}</a>{/if}</p>
        </header>

        <form class="form" onsubmit={submitStep} novalidate>
          {#if cur === 'welcome'}
            <div class="need">
              <p class="small"><strong>{t('setup.welcome.need')}</strong></p>
              <ul class="facts">
                <li><I.Bot size={18} aria-hidden="true" /><span>{t('setup.welcome.need_discord')}</span></li>
                <li><I.KeyRound size={18} aria-hidden="true" /><span>{t('setup.welcome.need_key')}</span></li>
                <li><I.Server size={18} aria-hidden="true" /><span>{t('setup.welcome.need_on')}</span></li>
              </ul>
            </div>
            {#if !session.value?.ready}
              <Field id="botlang" label={t('setup.welcome.bot_lang')} hint={t('setup.welcome.bot_lang_hint')}>
                {#snippet children({ id, describedby })}<Select {id} bind:value={botLang} options={botLangs} aria-describedby={describedby} />{/snippet}
              </Field>
            {:else}
              <div><Status tone="ok" label={t('setup.welcome.ready', { instance: session.value?.instance })} /></div>
            {/if}
            <details class="more">
              <summary class="small">{t('setup.welcome.more')}</summary>
              <div class="inside">
                {#if !session.value?.ready}
                  <Field id="inst" label={t('setup.welcome.instance')} hint={t('setup.welcome.instance_hint')}>
                    {#snippet children({ id, describedby })}<Input {id} bind:value={instance} aria-describedby={describedby} autocomplete="off" />{/snippet}
                  </Field>
                {/if}
                <div class="kv"><span class="muted">{t('setup.welcome.data_root')}</span><code class="break">{session.value?.data_root}</code></div>
                <ul class="facts">
                  <li><I.ShieldCheck size={18} aria-hidden="true" /><span>{t('setup.protect.fact_local', { bind: session.value?.bind })}</span></li>
                  <li><I.KeyRound size={18} aria-hidden="true" /><span>{t('setup.protect.fact_token', { tray: tp('platform.tray') })}</span></li>
                  <li><I.Terminal size={18} aria-hidden="true" /><span>{t('setup.protect.fact_ssh')}</span></li>
                </ul>
              </div>
            </details>
            {@render failure()}
          {:else if cur === 'model'}
            {#if modelStatus !== 'missing'}{@render keyState()}{/if}
            {#if done.model && cfg.doc?.limits?.monthly_budget_usd > 0}<p class="small">{t('setup.model.budget', { usd: usd(cfg.doc.limits.monthly_budget_usd, 0) })}</p>{/if}
            {#if keyFormOpen}{@render keyForm()}
            {:else if keyAccepted}<div><Button size="sm" onclick={async () => { editKey = true; await tick(); document.getElementById('key')?.focus() }}>{t('setup.model.change_key')}</Button></div>{/if}
          {:else if cur === 'discord'}
            {#if bot}
              <div id="bot-state" role="status" tabindex="-1"><Status tone={gateway.live ? 'ok' : 'info'} label={t(gateway.live ? 'setup.discord.live' : 'setup.discord.found', { name: bot.bot_name })} /></div>
              {#if !bot.message_content_portal}
                <div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><div class="body"><span>{t(bot.message_content_blocked ? 'setup.discord.content_blocked' : 'setup.discord.content_off')}</span>
                  <div class="row wrap"><Button size="sm" href={bot.portal_url} target="_blank" rel="noopener" data-native icon={I.ExternalLink}>{t('conn.intent_portal')}</Button><Button size="sm" variant="ghost" icon={I.RotateCcw} loading={askedAgain || (busy && !restarting)} onclick={lookAgain}>{t('setup.model.check_retry')}</Button></div>
                  {#if botErr}<span class="xs muted">{botErr}</span>{/if}</div></div>
              {/if}
              {@render connection()}
              <div class="invite">
                <p class="small"><strong>{t('setup.discord.invite')}</strong></p>
                {#if inServers.length}<p class="small">{t('setup.discord.in_servers', { names: inServers.join(', ') })}</p>{/if}
                <p class="small muted">{t('setup.discord.invite_hint')}</p>
                {@render inviteLink()}
                <p class="xs muted">{t('setup.discord.invite_later')}</p>
              </div>
              {#if editToken}{@render tokenForm()}
              {:else}{@render failure()}<div><Button size="sm" variant="ghost" onclick={async () => { editToken = true; await tick(); document.getElementById('dt')?.focus() }}>{t('setup.discord.change_token')}</Button></div>{/if}
            {:else}
              {#if discordEnabled && tokenSaved && !busy}<div id="bot-state" role="status" tabindex="-1"><Status tone="warn" label={t('setup.discord.unverified')} /></div>{/if}
              {#if botErr && botReason !== 'token_rejected'}{@render connection()}{/if}
              <ol class="how">
                <li>{t('setup.discord.how1')} <a href={DISCORD_PORTAL} target="_blank" rel="noopener">{t('conn.intent_portal')}</a></li>
                <li>{t('setup.discord.how2')}</li>
                <li>{t('setup.discord.how3')}</li>
              </ol>
              {@render tokenForm()}
            {/if}
          {:else if cur === 'room'}
            {#if rooms.choices.length}
              <Field id="pick" label={t('setup.room.pick')} error={pickErr || undefined}>
                {#snippet children({ id, describedby, invalid })}<Select {id} value={channelId} {invalid} aria-describedby={describedby} onchange={(e) => { const c = liveChannels.find((x) => x.id === (e.currentTarget as HTMLSelectElement).value); if (c) { channelId = c.id; guildId = c.guild_id; otherRoom() } }} options={[{ value: '', label: t('setup.room.pick_first') }, ...rooms.choices]} />{/snippet}
              </Field>
            {:else if needsRestart || !bot}
              <div class="callout warn"><span class="ic"><I.Info size={16} /></span><div class="body"><span>{t(needsRestart ? 'setup.discord.restart_needed' : 'setup.room.bot_first')}</span><div><Button size="sm" onclick={() => goTo('discord')}>{t('setup.room.to_discord')}</Button></div></div></div>
            {:else if gateway.live}
              <div class="callout"><span class="ic"><I.Info size={16} /></span><div class="body"><span>{t('setup.room.invite_first')}</span>{@render inviteLink()}</div></div>
            {/if}
            {#if rooms.hidden}<p class="xs muted">{t('setup.room.hidden', { n: rooms.hidden })}</p>{/if}
            <details class="more" use:unfold={!!idErr || (!!channelId && !rooms.choices.some((c) => c.value === channelId))}>
              <summary class="small">{t('setup.room.by_id')}</summary>
              <div class="inside">{@render roomIds()}</div>
            </details>
            <Field id="resp" label={t('rooms.respond')} hint={t(`rooms.respond_hint.${respond}`)}>
              {#snippet children({ id, describedby })}<Select {id} value={respond} onchange={(e) => (respondPicked = (e.currentTarget as HTMLSelectElement).value)} aria-describedby={describedby} options={['mention', 'always', 'command', 'off'].map((v) => ({ value: v, label: t(`rooms.respond.${v}`) }))} />{/snippet}
            </Field>
            {#if readsRooms}
              {#if respond === 'mention' || respond === 'always'}
                <Field id="names" label={t('persona.names_title')} hint={t('setup.room.names_hint')}>
                  {#snippet children({ id, describedby })}<Input {id} bind:value={names} oninput={() => (namesTouched = true)} aria-describedby={describedby} autocomplete="off" />{/snippet}
                </Field>
              {/if}
              <p class="small muted">{t('setup.room.memory')}</p>
            {/if}
            <div class="row"><Button type="submit" variant="primary" loading={busy} icon={I.Hash}>{t('setup.room.save')}</Button></div>
            {#if connecting}<p class="small muted" role="status">{t('setup.room.connecting')}</p>{/if}
            {#if gates.length}
              <div class="callout warn" role="status" data-see><span class="ic"><I.TriangleAlert size={16} /></span><div class="body">
                <strong>{t('setup.room.blocked')}</strong>
                <ul class="gates">{#each gates as g (g.key)}<li><span id="gate-{g.key}">{gateText(g)}</span> {#if stepOf[g.key]}<button type="button" class="link" aria-describedby="gate-{g.key}" onclick={() => goTo(stepOf[g.key])}>{t('why.go')}</button>{:else}<a href={g.route} aria-describedby="gate-{g.key}">{t('why.go')}</a>{/if}</li>{/each}</ul>
                <div><Button size="sm" icon={I.RotateCcw} loading={busy} onclick={lookAtRoom}>{t('setup.model.check_retry')}</Button></div>
              </div></div>
            {/if}
            {@render failure()}
          {:else if cur === 'test'}
            {@const noModel = !done.model}
            {#if needsModels}{@render recommended()}
            {:else if noModel && modelStatus !== 'checking' && modelStatus !== 'unknown'}
              <div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><div class="body"><span>{t('setup.test.needs_key')}</span><div><Button size="sm" onclick={() => goTo('model')}>{t('setup.test.to_key')}</Button></div></div></div>
            {/if}
            {#if done.room}
              {#if !practice.on}<InDiscord {bot} guild={guildId} channel={channelId} room={roomLabel} bind:answered={called} />{/if}
            {:else}
              <div class="callout warn"><span class="ic"><I.Info size={16} /></span><div class="body"><span>{t('setup.try.no_room')}</span><div><Button size="sm" onclick={() => goTo('room')}>{t('setup.try.to_room')}</Button></div></div></div>
            {/if}
            <details class="more" use:unfold={cfg.loaded && (!done.room || practice.on)}>
              <summary class="small">{t('setup.try.here')}</summary>
              <div class="inside">
                <Field id="msg" label={t('lab.message')} hint={t('setup.test.cost_note')}>
                  {#snippet children({ id, describedby })}<Input {id} bind:value={testMsg} placeholder={t('setup.test.example')} disabled={noModel} aria-describedby={describedby} />{/snippet}
                </Field>
                <div class="row"><Button type="submit" loading={busy} disabled={noModel} icon={I.Send}>{t('setup.test.send')}</Button></div>
                <div role="status">
                  {#if answer}
                    <div class="bubble" in:fly={{ y: 8, duration: 260 * d }}>
                      <img src="/brand/logo-mark.svg" alt="" width="28" height="28" />
                      <div><p>{answer.text || t('lab.silent')}</p><p class="xs muted num">{usd(answer.cost)} · {ms(answer.ms)}</p></div>
                    </div>
                  {/if}
                </div>
                {@render failure()}
              </div>
            </details>
            {#if !practice.on}<KeepRunning />{/if}
          {/if}
        </form>

        <div class="nav" bind:this={nav}>
          {#if step > 0}<Button variant="ghost" onclick={() => go(step - 1)} icon={I.ChevronLeft}>{t('setup.back')}</Button>{/if}
          <span class="spacer"></span>
          {#if cur === 'welcome'}
            <Button variant="primary" loading={busy} onclick={doWelcome} iconEnd={I.ArrowRight}>{session.value?.ready ? t('setup.next') : t('setup.welcome.start')}</Button>
          {:else if step < steps.length - 1}
            <Button variant={done[cur] ? 'primary' : 'secondary'} onclick={() => go(step + 1)} iconEnd={I.ArrowRight}>{done[cur] ? t('setup.next') : t('setup.later')}</Button>
          {:else}
            <Button variant="primary" onclick={leave} iconEnd={I.ArrowRight}>{t('setup.finish')}</Button>
          {/if}
        </div>
      </section>
    {/key}
  </main>
</div>

<style>
  .practice-cta {
    display: flex;
    flex-direction: column;
    gap: 6px;
    margin-top: var(--s-4);
    padding: 12px;
    border-radius: var(--r-lg);
    background: var(--practice-soft);
  }
  .setup {
    min-height: 100dvh;
    display: grid;
    grid-template-columns: 300px 1fr;
    background: var(--bg);
  }
  .rail {
    display: flex;
    flex-direction: column;
    gap: var(--s-4);
    padding: var(--s-8) var(--s-6);
    background: var(--surface);
    box-shadow: inset -1px 0 0 var(--border);
  }
  .brand {
    display: flex;
    align-items: center;
    gap: 10px;
    color: var(--text);
    text-decoration: none;
    font-size: var(--text-lg);
  }
  .steps {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .steps button {
    display: flex;
    align-items: center;
    gap: 12px;
    width: 100%;
    height: 44px;
    padding: 0 10px;
    border: 0;
    border-radius: var(--r);
    background: none;
    color: var(--text-muted);
    font-weight: 550;
    text-align: start;
    cursor: pointer;
    transition: background-color var(--dur-fast) var(--ease-out);
  }
  .steps button:disabled {
    cursor: not-allowed;
    opacity: 0.5;
  }
  .steps button:hover:not(:disabled) {
    background: var(--surface-2);
  }
  .cur button {
    background: var(--accent-soft);
    color: var(--text);
  }
  .n {
    display: grid;
    place-items: center;
    width: 24px;
    height: 24px;
    border-radius: 999px;
    background: var(--surface-3);
    font-size: var(--text-xs);
    font-weight: 700;
    transition: background-color var(--dur) var(--ease);
  }
  .done .n {
    background: var(--ok);
    color: #fff;
  }
  .cur .n {
    background: var(--accent);
    color: var(--on-accent);
  }
  /* Every step has the same frame: a header of fixed height, the step's card, and the buttons always on the same
     line at the bottom. A step that is longer than the window scrolls with the page, under the buttons. */
  .main {
    display: flex;
    justify-content: center;
    padding: var(--s-8) var(--s-6) 0;
    outline: none;
    overflow: clip; /* hides the step slide-in without becoming a scroll box (the sticky buttons need that) */
  }
  .panel {
    width: min(640px, 100%);
    display: flex;
    flex-direction: column;
    gap: var(--s-3);
  }
  .head {
    display: flex;
    flex-direction: column;
    gap: var(--s-3);
    flex: none;
  }
  .art {
    display: block;
    width: auto;
    max-width: 100%;
    height: clamp(72px, 15dvh, 132px);
    object-fit: contain;
    margin: 0 auto var(--s-2);
  }
  .kicker {
    color: var(--text-muted);
    font-weight: 650;
    font-size: var(--text-sm);
  }
  h1 {
    font-size: var(--text-3xl);
    letter-spacing: -0.03em;
    outline: none; /* it only takes the focus when a step opens */
  }
  .lead {
    color: var(--text-muted);
    font-size: var(--text-md);
    line-height: 1.55;
    min-height: calc(2 * 1.55em); /* one- and two-line leads take the same room */
  }
  .form {
    display: flex;
    flex-direction: column;
    gap: var(--s-4);
    margin-top: var(--s-4);
    padding: var(--s-5);
    border-radius: var(--r-xl);
    background: var(--surface);
    box-shadow: var(--shadow-border);
  }
  .need {
    display: grid;
    gap: var(--s-3);
  }
  .kv {
    display: flex;
    gap: var(--s-2);
    align-items: center;
    flex-wrap: wrap;
    font-size: var(--text-sm);
  }
  .body {
    display: grid;
    gap: var(--s-3);
    min-width: 0;
    flex: 1;
  }
  .choice {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--s-2) var(--s-4);
  }
  .choice p {
    flex: 1 1 18rem;
  }
  /* what to do at another site, in order; the last step has the same list */
  .form :global(.how) {
    display: grid;
    gap: var(--s-3);
    margin: 0;
    padding-inline-start: 1.4em;
    line-height: 1.55;
  }
  .form :global(.how li::marker) {
    font-weight: 650;
  }
  .failure {
    display: grid;
    justify-items: start;
    gap: var(--s-2);
  }
  .gates {
    display: grid;
    gap: var(--s-2);
    margin: 0;
    padding-inline-start: 1.2em;
  }
  .link {
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent-text);
    font: inherit;
    text-decoration: underline;
    cursor: pointer;
  }
  .invite {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding-top: var(--s-4);
    box-shadow: inset 0 1px 0 var(--border);
  }
  .facts {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: var(--s-3);
  }
  .facts li {
    display: flex;
    gap: var(--s-3);
    align-items: flex-start;
  }
  .facts :global(svg) {
    flex: none;
    color: var(--accent-text);
    margin-top: 2px;
  }
  .bubble {
    display: flex;
    gap: var(--s-3);
    padding: var(--s-3);
    border-radius: var(--r-lg);
    background: var(--surface-2);
  }
  .bubble img {
    border-radius: 999px;
    flex: none;
  }
  .more summary {
    width: fit-content;
    color: var(--text-muted);
    cursor: pointer;
  }
  .inside {
    display: grid;
    gap: var(--s-4);
    padding-top: var(--s-3);
  }
  .err {
    color: var(--danger);
    font-weight: 550;
    font-size: var(--text-sm);
  }
  .nav {
    --side: var(--s-2); /* wider than the card: its outline goes under as well */
    position: sticky;
    bottom: 0;
    display: flex;
    flex: none;
    gap: var(--s-2);
    align-items: center;
    margin: 0 calc(-1 * var(--side));
    padding: var(--s-3) var(--side) calc(var(--s-3) + env(safe-area-inset-bottom));
    background: var(--bg);
    box-shadow: 0 -1px 0 var(--border);
  }
  @media (min-width: 901px) {
    .rail {
      position: sticky;
      top: 0;
      height: 100dvh;
      overflow-y: auto;
    }
    /* as tall as the window even with little in it, so that the buttons do not move from step to step */
    .panel {
      align-self: start;
      min-height: min(100dvh - var(--s-8), 920px);
    }
    .nav {
      margin-top: auto;
    }
  }
  @media (min-width: 901px) and (max-height: 760px) {
    .art {
      display: none;
    }
  }
  @media (max-width: 900px) {
    .setup {
      grid-template-columns: minmax(0, 1fr); /* the scrolling step row must not widen the page */
      grid-template-rows: auto 1fr;
    }
    .rail {
      min-width: 0;
      gap: var(--s-3);
      padding: var(--s-3) var(--s-4);
      box-shadow: inset 0 -1px 0 var(--border);
    }
    /* the step itself should be on the first screen: what is only said once stays on the first page */
    .rail .muted.lead-in,
    .practice-cta.started {
      display: none;
    }
    .practice-cta {
      margin-top: 0;
    }
    .art {
      height: 72px;
    }
    .lead {
      min-height: 0;
    }
    .steps {
      position: relative; /* keeps the buttons' screen-reader text inside the scrolling row */
      flex-direction: row;
      overflow-x: auto;
    }
    .steps button {
      width: auto;
      white-space: nowrap;
    }
    .main {
      padding: var(--s-6) var(--s-4) 0;
    }
    .nav {
      --side: var(--s-4);
    }
  }
</style>
