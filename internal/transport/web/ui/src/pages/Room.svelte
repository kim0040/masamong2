<script lang="ts">
  import { untrack } from 'svelte'
  import { outcomeTone } from '../lib/outcomes'
  import { t, toolName, i18n } from '../lib/i18n.svelte'
  import { scrollable } from '../lib/scrollable'
  import { call } from '../lib/api.svelte'
  import { setPaused, pausedBy } from '../lib/pause'
  import { makeInvite } from '../lib/discord'
  import { adopt, dirtyKeys } from '../lib/draft'
  import { resource } from '../lib/resource.svelte'
  import { route, setQuery } from '../lib/router.svelte'
  import { cfg, useConfig, patchConfig, loadConfig } from '../lib/config.svelte'
  import { overview } from '../lib/overview.svelte'
  import { toast } from '../lib/toast.svelte'
  import { attachBlock, detachBlock } from '../lib/attach'
  import { channelByID } from '../lib/rooms'
  import { roomWords } from '../lib/rooms.svelte'
  import { relative, datetime, num, usd } from '../lib/format'
  import { blockState, stateTone, blockHref, isKakao } from '../lib/blocks'
  import PageHeader from '../components/PageHeader.svelte'
  import Card from '../components/Card.svelte'
  import Tabs from '../components/Tabs.svelte'
  import Status from '../components/Status.svelte'
  import Button from '../components/Button.svelte'
  import Segmented from '../components/Segmented.svelte'
  import Select from '../components/Select.svelte'
  import Field from '../components/Field.svelte'
  import TextArea from '../components/TextArea.svelte'
  import Switch from '../components/Switch.svelte'
  import SaveBar from '../components/SaveBar.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import LoadState from '../components/LoadState.svelte'
  import CopyButton from '../components/CopyButton.svelte'
  import Popover from '../components/Popover.svelte'
  import Input from '../components/Input.svelte'
  import Dialog from '../components/Dialog.svelte'
  import Confirm from '../components/Confirm.svelte'
  import Timeline from '../components/Timeline.svelte'
  import ParticipationCard from '../components/ParticipationCard.svelte'
  import RoomStyleCard from '../components/RoomStyleCard.svelte'
  import ConversationCard from '../components/ConversationCard.svelte'
  import RemindersList from '../components/RemindersList.svelte'
  import WeeklyUse from '../components/WeeklyUse.svelte'
  import WhyNoAnswer from '../components/WhyNoAnswer.svelte'
  import { personaOptionsFor } from '../lib/persona'
  import { watchApplyTargets } from '../lib/watchapply'
  import { areaIndex, areaNames, areaState } from '../lib/watchareas'
  import * as I from '../lib/icons'

  let { params }: { params: { guild: string; channel: string } } = $props()
  useConfig()
  const g = $derived(params.guild)
  const c = $derived(params.channel)
  const list = resource<any>('channels.list', () => ({}), { live: ['config', 'discord'] })
  const personas = resource<any>('personas.list')
  const tools = resource<any>('tools.list', () => ({}), { live: ['config'] })
  const blocks = resource<any>('memory.blocks.list', () => ({}), { live: ['config', 'memory', 'job'] })
  const turns = resource<any>('turns.list', () => ({ guild_id: g, channel_id: c, limit: 20, lab: 'all' }), { live: ['turn'] })
  const ops = resource<any>('channels.ops_log', () => ({ guild_id: g, channel_id: c }), { live: ['config'] })
  const perms = resource<any>('channels.permissions', () => ({ guild_id: g, channel_id: c }), { live: ['discord', 'config'] })

  let whyOpen = $state(false)
  let tab = $state(route.query.get('tab') ?? 'behavior')
  // a ?tab= link to this room that arrives while its page is already open selects that tab
  // (only the query is tracked: a click on another tab is not undone by the link that opened the page)
  $effect(() => {
    const qt = route.query.get('tab')
    untrack(() => {
      if (qt && qt !== tab) tab = qt
    })
  })
  // the tab in view is part of the address, so going back or reloading returns to it
  $effect(() => {
    const cur = tab
    void g, c
    untrack(() => {
      if ((route.query.get('tab') ?? 'behavior') !== cur) setQuery({ tab: cur })
    })
  })
  const ch = $derived((list.data?.channels ?? []).find((x: any) => x.id === c && x.guild_id === g))
  const roomLabel = $derived(channelByID(ch?.name, c, roomWords(), list.data).label)
  const guildName = $derived.by(() => {
    const n = (list.data?.guilds ?? []).find((x: any) => x.id === g)?.name
    return n && n !== g ? n : ''
  })
  const pol = $derived(cfg.doc?.guilds?.[g]?.channels?.[c] ?? {})
  const paused = $derived(pausedBy(overview.data?.pause, g, c))

  // editable copy of the behavior form
  let form = $state({ respond: 'mention', persona_ref: '', rules: '', capture: false, logging_level: 'ops', memory_use: 'on', disaster_alerts: 'on', update_news: 'off', watch_level: [] as { region: string; level: string }[] })
  let base = $state('')
  let saving = $state(false)
  // the configuration revision the saved area levels on screen were read at: the loaded document's,
  // taken only while it holds the same levels as the room list. An edited map is saved against it, so
  // levels saved elsewhere meanwhile are a conflict instead of being overwritten.
  let watchRev = 0
  const levelsKey = (m: Record<string, number> | undefined) => JSON.stringify(Object.entries(m ?? {}).sort(([a], [b]) => a.localeCompare(b)))
  $effect(() => {
    if (!ch) return
    const watch_level = Object.entries(ch.watch_level ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([region, level]) => ({ region, level: String(level) }))
    const f = { respond: ch.respond, persona_ref: ch.persona_ref, rules: pol.rules ?? '', capture: !!ch.capture, logging_level: ch.logging_level, memory_use: ch.memory_use, disaster_alerts: ch.disaster_alerts === false ? 'off' : 'on', update_news: ch.update_news === true ? 'on' : 'off', watch_level }
    const adopted = adopt(f, base)
    if (adopted) {
      form = adopted.form
      base = adopted.base
    }
    if (cfg.loaded && levelsKey(pol.watch_level) === levelsKey(ch.watch_level)) watchRev = cfg.revision
  })
  // the area levels are edited only while alerts reach this room; a hidden draft is dropped, never saved
  const watchShown = $derived(form.disaster_alerts === 'on' && form.respond !== 'off')
  const dirty = $derived(dirtyKeys(base, form, (k) => k === 'watch_level' && !watchShown).length)
  async function save() {
    const { watch_level, ...rest } = form
    const input: Record<string, unknown> = { guild_id: g, channel_id: c, ...rest, capture: form.capture ? 'true' : 'false' }
    // sent only when edited here, so saving another field never replaces levels saved meanwhile
    if (watchShown && base && JSON.stringify(watch_level) !== JSON.stringify(JSON.parse(base).watch_level)) {
      const entries = watch_level.map(({ region, level }) => [region.trim(), Number(level)] as const)
      if (entries.some(([region]) => !region) || new Set(entries.map(([region]) => region)).size !== entries.length) {
        toast('error', t('room.watch_region_invalid'))
        return
      }
      input.watch_level = Object.fromEntries(entries)
    }
    saving = true
    try {
      const r = await call('channels.configure', input, input.watch_level ? { base_revision: watchRev } : {})
      if (r.ok) {
        toast('ok', t('rooms.saved'))
        await Promise.all([list.refresh(), loadConfig(true)])
        base = '' // only now: before the new values are here the form would jump back to the old ones
      } else if (r.error?.code === 'CONFIG_CONFLICT') {
        // the levels were saved elsewhere since this form read them: show the newest, then save again on purpose
        await Promise.all([list.refresh(), loadConfig(true)])
        toast('warn', t('config.conflict_title'), t('config.conflict_body'))
      } else toast('error', t('config.save_failed'), r.error?.message)
    } finally {
      saving = false // not before the new values are here: until then the bar would offer what was just saved again
    }
  }

  async function setPause(v: boolean) {
    const r = await setPaused({ scope: 'channel', guild_id: g, channel_id: c }, v)
    r.ok ? toast(v ? 'warn' : 'ok', v ? t('rooms.paused_toast') : t('rooms.resumed_toast')) : toast('error', t('pause.failed'), r.message)
  }
  // the server's pause holds whatever this room's own switch says: it is resumed as a server
  async function resumeServer() {
    const r = await setPaused({ scope: 'guild', guild_id: g }, false)
    r.ok ? toast('ok', t('room.resumed_server')) : toast('error', t('pause.failed'), r.message)
  }

  // per-channel tool switch: default (follow instance) | on | off
  const toolState = (id: string): 'default' | 'on' | 'off' => (pol.tools?.[id] === true ? 'on' : pol.tools?.[id] === false ? 'off' : 'default')
  async function setTool(id: string, v: 'default' | 'on' | 'off') {
    const path = ['guilds', g, 'channels', c, 'tools', id]
    await patchConfig(v === 'default' ? [{ path, op: 'unset' }] : [{ path, value: v === 'on' }], { success: t('rooms.tool_saved') })
  }

  // memory: this channel's own conversation plus the blocks connected to it
  const dir = $derived(((blocks.data?.channels ?? []) as any[]).find((x) => x.guild_id === g && x.channel_id === c))
  const allBlocks = $derived(((blocks.data?.blocks ?? []) as any[]))
  const ownBlock = $derived(allBlocks.find((b) => b.source_room === `discord:${g}:${c}`))
  const attached = $derived(((dir?.attached ?? []) as any[]).map((a) => ({ ...a, block: allBlocks.find((b) => b.source_room === a.source_room) })))
  const attachable = $derived(allBlocks.filter((b) => (b.message_count ?? 0) > 0 && b.source_room !== `discord:${g}:${c}` && !attached.some((a) => a.source_room === b.source_room)))
  async function attach(b: any, close: () => void) {
    close()
    await attachBlock({ guild_id: g, channel_id: c, block_id: b.block_id }, { block: b.label, channel: roomLabel }, blocks.refresh)
  }
  const detach = (a: any) => detachBlock({ guild_id: g, channel_id: c, block_id: a.block_id }, { block: a.label || t('connect.stale'), channel: roomLabel }, blocks.refresh, a.stale)
  // a block that is gone cannot be connected again: asked first
  let gone = $state<any>(null)
  let goneOpen = $state(false)
  // try before saving: a lab turn (nothing sent to Discord) with the edited persona and rules
  const persona = $derived((personas.data?.personas ?? []).find((p: any) => p.id === form.persona_ref))
  // persona choices: the room's language first, other languages labelled, hidden ones left out
  const roomLang = $derived.by(() => {
    const cur = (personas.data?.personas ?? []).find((p: any) => p.id === form.persona_ref)
    return cur?.locale || cfg.doc?.guilds?.[g]?.locale || cfg.doc?.i18n?.default_locale || i18n.lang
  })
  const personaOptions = $derived(personaOptionsFor((personas.data?.personas ?? []) as any[], roomLang, form.persona_ref))
  const savedForm = $derived(base ? JSON.parse(base) : form)
  const draftDiffers = $derived(savedForm.persona_ref !== form.persona_ref || (savedForm.rules ?? '') !== (form.rules ?? ''))
  type Try = { id: number; q: string; compare: boolean; draft?: any; saved?: any; pending: boolean }
  let tryMsg = $state('')
  let tryCompare = $state(true)
  let tries = $state<Try[]>([])
  let trySeq = 0
  async function tryDraft() {
    const q = tryMsg.trim()
    if (!q) return
    tryMsg = ''
    const id = ++trySeq
    const compare = tryCompare && draftDiffers
    tries = [{ id, q, compare, pending: true }, ...tries].slice(0, 6)
    const input = { guild_id: g, channel_id: c, message: q, speaker: t('lab.default_speaker') }
    const [a, b] = await Promise.all([
      call('chat.respond', { ...input, persona_ref: form.persona_ref, draft_rules: form.rules ?? '' }),
      compare ? call('chat.respond', input) : Promise.resolve(null),
    ])
    const x = tries.find((y) => y.id === id)
    if (!x) return
    x.pending = false
    x.draft = a.ok ? a.output : { error: a.error?.message }
    if (b) x.saved = b.ok ? b.output : { error: b.error?.message }
  }
  function tryKey(e: KeyboardEvent) {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault()
      void tryDraft()
    }
  }

  // memory workspace: catch-up, summary and timeline of this channel
  const backfill = resource<any>('memory.backfill', () => ({ status: true }), { live: ['memory', 'job'] })
  const lastBackfill = $derived(((backfill.data?.last?.channels ?? []) as any[]).find((x) => x.guild_id === g && x.channel_id === c))
  let catching = $state(false)
  async function catchUp() {
    catching = true
    const r = await call('memory.backfill', { guild_id: g, channel_id: c })
    catching = false
    if (r.ok) toast('ok', t('room.backfill_done', { n: num(r.output.report?.stored ?? 0) }))
    else toast('error', t('common.failed'), r.error?.message)
    void backfill.refresh()
  }
  const summary = resource<any>('summaries.channel', () => ({ guild_id: g, channel_id: c, saved: true }))
  let summarizing = $state(false)
  async function summarize(refresh: boolean) {
    summarizing = true
    const r = await call('summaries.channel', { guild_id: g, channel_id: c, ...(refresh ? { refresh: true } : {}) })
    summarizing = false
    if (!r.ok) return toast('error', t('common.failed'), r.error?.message)
    if (r.output.status === 'empty') return toast('warn', r.output.card?.text ?? t('room.summary_too_few'))
    void summary.refresh()
  }

  // the KMA areas the bot has seen: offered while an area is typed, and what an unsaved area is checked with
  const alertAreas = resource<any>('disasters.alerts', () => ({ areas: true }))
  const seenAreas = $derived(areaIndex(alertAreas.data?.areas))
  let typingArea = $state(-1) // the row whose area field has the focus
  function useArea(i: number, name: string) {
    form.watch_level[i].region = name
    document.getElementById(`watch-region-${i}`)?.focus() // the button that was pressed is gone now
  }

  // "per server" in the owner's words: one room's saved alert switch and area levels copied to the
  // other rooms of this server (channels.configure on each — no new Action needed)
  const watchCount = $derived(Object.keys(ch?.watch_level ?? {}).length)
  // only the rooms the bot can see: hidden channels and offline configured rooms are not targets
  const sameGuild = $derived(watchApplyTargets(list.data?.channels, g, c))
  let applyAllOpen = $state(false)
  async function applyAlertsToGuild() {
    // everything the batch needs is read once at the confirm: the saved settings, the target rooms
    // and the revision they were read at. Navigating while the writes run cannot move the write.
    const targets = sameGuild
    const src = savedForm
    const input = { disaster_alerts: src.disaster_alerts, watch_level: Object.fromEntries((src.watch_level ?? []).map((w: { region: string; level: string }) => [w.region, Number(w.level)])) }
    if (!cfg.loaded || !cfg.revision) return // the revision the batch is checked against must be known
    let rev = cfg.revision
    let ok = 0
    for (const x of targets) {
      // each write goes against the revision the previous one left: a change saved elsewhere between
      // two writes stops the batch on a conflict instead of being overwritten silently
      const r = await call('channels.configure', { guild_id: x.guild_id, channel_id: x.channel_id, ...input }, { base_revision: rev })
      if (r.ok) {
        ok++
        if (r.revision) rev = r.revision
      } else if (r.error?.code === 'CONFIG_CONFLICT') {
        await Promise.all([list.refresh(), loadConfig(true)])
        return toast('warn', t('config.conflict_title'), t('config.conflict_body'))
      }
    }
    toast(ok === targets.length ? 'ok' : 'warn', t('room.watch_apply_done', { n: ok, total: targets.length }))
    void list.refresh()
  }

  // copy this room's saved settings to other rooms
  let copyOpen = $state(false)
  let copyWhat = $state<Record<string, boolean>>({ reply: true, alerts: false, memory: false, logging: false, tools: false })
  let copyTo = $state<Set<string>>(new Set())
  let copying = $state(false)
  const others = $derived(((list.data?.channels ?? []) as any[]).filter((x) => !(x.id === c && x.guild_id === g)))
  const guildLabel = (id: string) => (list.data?.guilds ?? []).find((x: any) => x.id === id)?.name ?? id
  function toggleCopy(k: string) {
    const s = new Set(copyTo)
    s.has(k) ? s.delete(k) : s.add(k)
    copyTo = s
  }
  async function copySettings() {
    copying = true
    const src = savedForm
    const input: Record<string, unknown> = {}
    if (copyWhat.reply) Object.assign(input, { respond: src.respond, persona_ref: src.persona_ref, rules: src.rules ?? '' })
    if (copyWhat.alerts) Object.assign(input, { disaster_alerts: src.disaster_alerts, watch_level: Object.fromEntries((src.watch_level ?? []).map((w: { region: string; level: string }) => [w.region, Number(w.level)])) })
    if (copyWhat.memory) Object.assign(input, { memory_use: src.memory_use, capture: src.capture ? 'true' : 'false' })
    if (copyWhat.logging) input.logging_level = src.logging_level
    const tools = { ...(pol.tools ?? {}) }
    let ok = 0
    const toolOps: any[] = []
    for (const k of copyTo) {
      const [tg, tc] = k.split(':')
      if (Object.keys(input).length && !(await call('channels.configure', { guild_id: tg, channel_id: tc, ...input })).ok) continue
      ok++
      const path = ['guilds', tg, 'channels', tc, 'tools']
      if (copyWhat.tools) toolOps.push(Object.keys(tools).length ? { path, value: tools } : { path, op: 'unset' })
    }
    if (toolOps.length) {
      await loadConfig(true) // channels.configure moved the revision on
      if (!(await patchConfig(toolOps, { quiet: true })).ok) ok = 0
    }
    copying = false
    toast(ok === copyTo.size ? 'ok' : 'warn', t('room.copy_done', { n: ok, total: copyTo.size }))
    copyOpen = false
    copyTo = new Set()
    void list.refresh()
  }

  let invite = $state('')
  let inviteErr = $state('')
  async function getInvite() {
    // preselect this room's server so the invite (or a re-invite with more permissions) lands here
    const r = await makeInvite(g)
    if (r.url) invite = r.url
    else inviteErr = r.message
  }
</script>

<PageHeader title={roomLabel} description={guildName ? t('room.desc', { guild: guildName }) : t('rooms.server.unnamed')} crumbs={[{ href: '/rooms', label: t('nav.rooms') }]}>
  {#snippet actions()}
    <Button variant="ghost" icon={I.CircleHelp} onclick={() => (whyOpen = true)}>{t('why.title')}</Button>
    <Button href="/lab?guild={g}&channel={c}" icon={I.FlaskConical}>{t('room.test_here')}</Button>
    <Button data-tour="room-copy" variant="ghost" icon={I.Copy} onclick={() => (copyOpen = true)} disabled={!ch}>{t('room.copy')}</Button>
    {#if paused === 'guild'}<Button variant="primary" icon={I.Play} onclick={resumeServer}>{t('room.resume_server')}</Button>
    {:else if paused}<Button variant="primary" icon={I.Play} onclick={() => setPause(false)}>{t('room.resume')}</Button>
    {:else}<Button variant="secondary" icon={I.Pause} onclick={() => setPause(true)}>{t('room.pause')}</Button>{/if}
  {/snippet}
  <div class="row">
    {#if ch}
      <Status tone={ch.live ? 'ok' : ch.practice ? 'info' : 'neutral'} label={ch.live ? t('rooms.live') : ch.practice ? t('rooms.practice') : t('rooms.offline')} size="sm" />
      {#if paused}<Status tone="warn" label={t(paused === 'guild' ? 'room.server_paused' : 'rooms.paused')} size="sm" />{/if}
      {#if !ch.configured}<span class="chip">{t('rooms.defaults')}</span>{/if}
      {#if watchCount}<span class="chip">{t('room.watch_chip', { n: watchCount })}</span>{/if}
    {/if}
  </div>
  <details class="ids">
    <summary class="xs subtle">{t('room.ids')}</summary>
    <dl class="xs">
      <dt class="subtle">{t('room.server_id')}</dt>
      <dd><code>{g}</code><CopyButton text={g} label={t('room.copy_server_id')} /></dd>
      <dt class="subtle">{t('room.channel_id')}</dt>
      <dd><code>{c}</code><CopyButton text={c} label={t('room.copy_channel_id')} /></dd>
    </dl>
  </details>
</PageHeader>

<WhyNoAnswer bind:open={whyOpen} guild={g} channel={c} />

<div data-tour="room-tabs"><Tabs id="room" bind:active={tab} tabs={[
  { id: 'behavior', label: t('room.tab.behavior'), icon: I.SlidersHorizontal },
  { id: 'memory', label: t('room.tab.memory'), icon: I.Brain },
  { id: 'tools', label: t('room.tab.tools'), icon: I.Wrench },
  { id: 'activity', label: t('room.tab.activity'), icon: I.History },
  { id: 'access', label: t('room.tab.access'), icon: I.ShieldCheck }]} /></div>

<div class="panel" role="tabpanel" id="room-panel-{tab}" aria-labelledby="room-tab-{tab}">
  {#if !list.data}
    <LoadState res={list}><Card><Skeleton lines={6} /></Card></LoadState>
  {:else if !ch}
    <Card><EmptyState pose="lost" title={t('room.not_found')} description={t('room.not_found_body')}><Button href="/rooms">{t('nav.rooms')}</Button></EmptyState></Card>
  {:else if tab === 'behavior'}
    {#if perms.data?.known && (perms.data.thread_missing ?? []).length}
      <div class="callout warn threadwarn"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('room.thread_missing', { perms: perms.data.thread_missing.map((p: string) => t(`perm.${p}`)).join(', ') })}</span><Button size="sm" variant="ghost" onclick={() => (tab = 'access')}>{t('room.thread_missing_go')}</Button></div>
    {/if}
    <div class="cols">
      <Card title={t('room.respond_title')} description={t('room.respond_desc')}>
        <div class="stack">
          <Segmented label={t('rooms.respond')} bind:value={form.respond} options={['always', 'mention', 'command', 'off'].map((v) => ({ value: v, label: t(`rooms.respond.${v}`) }))} />
          <p class="small muted">{t(`rooms.respond_hint.${form.respond}`)}</p>
          <Switch checked={form.disaster_alerts === 'on'} disabled={form.respond === 'off'} onchange={(v) => (form.disaster_alerts = v ? 'on' : 'off')} label={t('room.disaster_alerts')} hint={form.respond === 'off' ? t('room.disaster_alerts_off_respond') : t('room.disaster_alerts_hint')} />
          <!-- the levels stay visible while the switch is off: the fieldset is disabled then, with a
               one-line explanation of what turns it on -->
          <fieldset class="watch-levels stack" disabled={!watchShown}>
            <legend>{t('room.watch_levels')}</legend>
            {#if watchShown}<p class="small muted">{t('room.watch_hint')}</p>
            {:else}<p class="small muted">{form.respond === 'off' ? t('room.watch_off_respond') : t('room.watch_off_alerts')}</p>{/if}
            <datalist id="watch-areas">{#each areaNames(alertAreas.data?.areas) as area (area)}<option value={area}></option>{/each}</datalist>
            {#each form.watch_level as row, i}
                <!-- an area shows the KMA area it matches, or that it brings no warnings, with what it may mean -->
                {@const key = row.region.trim()}
                {@const st = areaState(row.region, ch.watch_areas, ch.watch_level, seenAreas, typingArea === i)}
                {@const name = key || t('room.watch_row', { n: i + 1 })}
                <div class="watch-row">
                  <Input id="watch-region-{i}" list="watch-areas" autocomplete="off" aria-label={t('room.watch_region')} placeholder={t('room.watch_region')} bind:value={row.region} aria-describedby={st.area || st.unknown ? `watch-area-${i}` : undefined} onfocus={() => (typingArea = i)} onblur={() => (typingArea = -1)} />
                  <Select aria-label={t('room.watch_level_of', { area: name })} bind:value={row.level} options={['1','2','3','4','5'].map(value => ({ value, label: value }))} />
                  <Button size="sm" aria-label={t('room.watch_remove_of', { area: name })} onclick={() => form.watch_level.splice(i, 1)}>{t('room.watch_remove')}</Button>
                  <!-- always there, so that a screen reader hears the answer when the field is left -->
                  <div id="watch-area-{i}" class="watch-area xs" aria-live="polite">
                    {#if st.area}<span class="muted">{t('room.watch_matched', { area: st.area })}</span>
                    {:else if st.unknown}<span class="warn-text"><I.TriangleAlert size={12} aria-hidden="true" />{t('room.watch_unknown')}</span>{/if}
                  </div>
                  {#if st.meant.length}
                    <div class="watch-area meant" role="group" aria-labelledby="watch-meant-{i}">
                      <span id="watch-meant-{i}" class="xs">{t('room.watch_suggest')}</span>
                      {#each st.meant as area (area)}<Button size="sm" aria-label={t('room.watch_use', { area: key, suggestion: area })} onclick={() => useArea(i, area)}>{area}</Button>{/each}
                    </div>
                  {/if}
                </div>
              {/each}
            {#if ch.watch_areas && !ch.watch_areas.checked}<p class="xs muted">{t('room.watch_unchecked')}</p>{/if}
            {#if watchShown && !form.watch_level.length}
              <div class="callout"><span class="ic"><I.Info size={16} /></span><span>{t('room.watch_empty')}</span></div>
            {/if}
            <div class="row">
              <Button size="sm" onclick={() => form.watch_level.push({ region: '', level: '2' })}>{t('room.watch_add')}</Button>
              {#if sameGuild.length}
                <span class="spacer"></span>
                <Button size="sm" variant="ghost" icon={I.Copy} disabled={!cfg.loaded} onclick={() => (applyAllOpen = true)}>{t('room.watch_apply')}</Button>
              {/if}
            </div>
            <details><summary class="small">{t('room.watch_guide')}</summary>
              <ol class="small">{#each [1,2,3,4,5] as level}<li>{t(`room.watch_level.${level}`)}</li>{/each}</ol>
            </details>
          </fieldset>
          <Switch checked={form.update_news === 'on'} disabled={form.respond === 'off'} onchange={(v) => (form.update_news = v ? 'on' : 'off')} label={t('room.update_news')} hint={form.respond === 'off' ? t('room.update_news_off_respond') : t('room.update_news_hint')} />
          <Field id="persona" label={t('rooms.col.persona')} hint={t('room.persona_hint')}>
            {#snippet children({ id, describedby })}<Select {id} aria-describedby={describedby} bind:value={form.persona_ref} options={personaOptions} />{/snippet}
          </Field>
          {#if persona}
            <details class="style">
              <summary class="small">{t('room.persona_style')}</summary>
              <p class="small muted pre">{persona.style}</p>
              <a class="xs" href="/persona">{t('room.persona_edit')}</a>
            </details>
          {/if}
          <Field id="rules" label={t('room.rules')} hint={t('room.rules_hint', { n: (form.rules ?? '').length })}>
            {#snippet children({ id, describedby })}<TextArea {id} aria-describedby={describedby} bind:value={form.rules} maxlength={2000} rows={5} placeholder={t('room.rules_ph')} />{/snippet}
          </Field>
        </div>
      </Card>
      <Card title={t('room.try_title')} description={t('room.try_desc')} data-tour="room-try">
        {#snippet actions()}<Button size="sm" variant="ghost" href="/lab?guild={g}&channel={c}&persona={encodeURIComponent(form.persona_ref)}" iconEnd={I.ArrowRight}>{t('room.try_more')}</Button>{/snippet}
        <div class="stack">
          <div class="row">
            {#if draftDiffers}<span class="chip accent">{t('room.try_using_draft')}</span>{:else}<span class="chip">{t('room.try_using_saved')}</span>{/if}
          </div>
          <TextArea bind:value={tryMsg} rows={2} placeholder={t('room.try_ph')} aria-label={t('room.try_ph')} onkeydown={tryKey} />
          <div class="row">
            {#if draftDiffers}<Switch bind:checked={tryCompare} label={t('room.try_compare')} />{/if}
            <span class="spacer"></span>
            <Button variant="primary" icon={I.Send} onclick={tryDraft} disabled={!tryMsg.trim()}>{t('room.try_send')}</Button>
          </div>
          {#if tries.length === 0}
            <p class="small muted">{t('room.try_empty')}</p>
          {:else}
            <ul class="tries">
              {#each tries as tr (tr.id)}
                <li>
                  <p class="q small"><I.CircleUser size={14} aria-hidden="true" />{tr.q}</p>
                  <div class="answers" class:two={tr.compare}>
                    {#each tr.compare ? [['draft', tr.draft], ['saved', tr.saved]] : [['draft', tr.draft]] as [side, out]}
                      <div class="ans">
                        {#if tr.compare}<span class="xs muted">{t(`room.try_${side}`)}</span>{/if}
                        {#if tr.pending && !out}<Skeleton lines={2} />
                        {:else if out?.error}<p class="small err">{out.error}</p>
                        {:else if out}<p class="small pre">{out.answer || t('room.try_no_answer')}</p><span class="xs subtle num">{t('room.try_meta', { cost: usd(out.cost_usd ?? 0, 4), n: out.hits ?? 0 })}</span>{/if}
                      </div>
                    {/each}
                  </div>
                </li>
              {/each}
            </ul>
          {/if}
        </div>
      </Card>
      <ConversationCard guild={g} channel={c} />
      <RoomStyleCard guild={g} channel={c} />
      <ParticipationCard guild={g} channel={c} />
      <Card title={t('room.collect_title')} description={t('room.collect_desc')}>
        <div class="stack">
          <Field id="log" label={t('room.logging')} hint={t('room.logging_hint')}>
            {#snippet children({ id, describedby })}<Select {id} aria-describedby={describedby} bind:value={form.logging_level} options={['off', 'errors', 'ops'].map((v) => ({ value: v, label: t(`room.logging.${v}`) }))} />{/snippet}
          </Field>
        </div>
      </Card>
    </div>
  {:else if tab === 'memory'}
    <div class="cols">
      <Card title={t('room.memory_title')} description={t('room.memory_desc')}>
        <div class="stack">
          <Switch checked={form.memory_use === 'on'} onchange={(v) => (form.memory_use = v ? 'on' : 'off')} label={t('room.memory_use')} hint={t('room.memory_use_hint')} />
          <Switch bind:checked={form.capture} label={t('room.capture')} hint={t('room.capture_hint')} />
          {#if form.capture && !cfg.doc?.memory?.capture}<div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('block.capture_global_off')}</span><Button size="sm" variant="primary" onclick={() => patchConfig([{ path: ['memory', 'capture'], value: true }], { success: t('block.capture_global_on') })}>{t('block.capture_global_turn_on')}</Button></div>{/if}
        </div>
      </Card>
      <Card title={t('room.blocks_title')} description={t('room.blocks_desc')}>
        {#snippet actions()}<Button size="sm" variant="ghost" href="/blocks?view=channels" iconEnd={I.ArrowRight}>{t('room.manage_blocks')}</Button>{/snippet}
        <ul class="mem">
          <li class="own">
            <span class="mi"><I.Hash size={15} aria-hidden="true" /></span>
            <span class="ml"><strong>{t('connect.own')}</strong><span class="xs muted">{ownBlock?.message_count ? t('blocks.meta.messages', { n: num(ownBlock.message_count) }) : form.capture ? t('connect.own_waiting') : t('connect.own_off')}</span></span>
            {#if ownBlock?.message_count}<a class="xs" href={blockHref(ownBlock.source_room)}>{t('room.open_block')}</a>{/if}
          </li>
          {#each attached as a (a.block_id)}
            <li>
              <span class="mi">{#if a.block && isKakao(a.block)}<I.MessagesSquare size={15} aria-hidden="true" />{:else}<I.Hash size={15} aria-hidden="true" />{/if}</span>
              <span class="ml">
                {#if a.stale}<strong class="stale">{t('connect.stale')}</strong><span class="xs muted">{t('room.stale_hint')}</span>
                {:else}<a href={blockHref(a.source_room)}><strong>{a.label}</strong></a>{#if a.block}<span class="xs muted">{t('blocks.meta.messages', { n: num(a.block.message_count) })}</span>{/if}{/if}
              </span>
              {#if a.block && blockState(a.block) !== 'ready'}<Status tone={stateTone[blockState(a.block)]} label={t(`blocks.state.${blockState(a.block)}`)} size="sm" />{/if}
              <Button size="sm" variant="danger-ghost" icon={I.X} onclick={() => (a.stale ? ((gone = a), (goneOpen = true)) : detach(a))}>{t('room.detach')}</Button>
            </li>
          {/each}
        </ul>
        <div style:margin-top="12px">
          <Popover label={t('room.attach')} width={320} align="start">
            {#snippet trigger({ toggle, expanded, id })}
              <Button size="sm" icon={I.Plus} onclick={toggle} aria-expanded={expanded} aria-controls={expanded ? id : undefined} aria-haspopup="dialog" disabled={!attachable.length}>{t('room.attach')}</Button>
            {/snippet}
            {#snippet children({ close })}
              <ul class="menu">
                {#each attachable as b (b.source_room)}
                  <li><button type="button" onclick={() => attach(b, close)}><span class="mi">{#if isKakao(b)}<I.MessagesSquare size={14} />{:else}<I.Hash size={14} />{/if}</span><span class="ml">{b.label}<span class="xs muted"> · {t('blocks.meta.messages', { n: num(b.message_count) })}</span></span></button></li>
                {/each}
              </ul>
            {/snippet}
          </Popover>
          {#if !attachable.length && !attached.length}<p class="xs muted" style:margin-top="8px">{t('room.no_blocks_yet')} <a href="/blocks?import=1">{t('blocks.import')}</a></p>{/if}
        </div>
      </Card>
      <Card title={t('room.summary_title')} description={t('room.summary_desc')}>
        {#snippet actions()}
          {#if summary.data?.status === 'ok'}<Button size="sm" variant="ghost" icon={I.RotateCcw} loading={summarizing} onclick={() => summarize(true)}>{t('room.summary_refresh')}</Button>{/if}
          <Button size="sm" icon={I.Sparkles} loading={summarizing} onclick={() => summarize(false)}>{summary.data?.status === 'ok' ? t('room.summary_update') : t('room.summary_make')}</Button>
        {/snippet}
        {#if !summary.data}<LoadState res={summary}><Skeleton lines={3} /></LoadState>
        {:else if summary.data.status === 'ok'}
          <p class="small pre">{summary.data.summary}</p>
          <p class="xs subtle num" style:margin-top="8px">{t('room.summary_meta', { at: datetime(summary.data.updated_at), n: num(summary.data.messages) })}</p>
        {:else}<p class="small muted">{savedForm.capture ? t('room.summary_none') : t('room.summary_needs_capture')}</p>{/if}
      </Card>
      <Card title={t('room.backfill_title')} description={t('room.backfill_desc', { days: backfill.data?.days ?? 7 })}>
        {#snippet actions()}<Button size="sm" icon={I.RefreshCw} loading={catching} disabled={!savedForm.capture} onclick={catchUp}>{t('room.backfill_run')}</Button>{/snippet}
        {#if !savedForm.capture}<p class="small muted">{t('room.backfill_needs_capture')}</p>
        {:else if backfill.data && !backfill.data.days}<p class="small muted">{t('room.backfill_off')} <a href="/settings?section=memory">{t('room.backfill_settings')}</a></p>
        {:else if lastBackfill}
          <p class="small">{t('room.backfill_last', { at: relative(backfill.data.last.at), read: num(lastBackfill.read), stored: num(lastBackfill.stored) })}</p>
          {#if lastBackfill.skipped}<p class="xs muted">{lastBackfill.skipped === 'never_captured' || lastBackfill.skipped === 'no_history' ? t(`room.backfill_skip.${lastBackfill.skipped}`) : lastBackfill.skipped}</p>{/if}
          {#if lastBackfill.truncated}<p class="xs muted">{t('room.backfill_truncated')}</p>{/if}
        {:else}<p class="small muted">{t('room.backfill_never')}</p>{/if}
      </Card>
    </div>
    <div style:margin-top="var(--s-4)">
      <Card title={t('room.timeline_title')} description={t('room.timeline_desc')}>
        {#snippet actions()}<Button size="sm" variant="ghost" href="/lab?guild={g}&channel={c}" icon={I.Search}>{t('room.search_memory')}</Button>{/snippet}
        <Timeline scope={{ guild_id: g, channel_id: c }} own={`discord:${g}:${c}`} />
      </Card>
    </div>
  {:else if tab === 'tools'}
    <Card padded={false} title={t('room.tools_title')} description={t('room.tools_desc')}>
      {#if !tools.data}<div style:padding="20px"><LoadState res={tools}><Skeleton lines={6} /></LoadState></div>{:else}
        <div use:scrollable class="table-scroll">
          <table class="table">
            <thead><tr><th>{t('tools.col.tool')}</th><th>{t('room.tools_global')}</th><th>{t('room.tools_here')}</th></tr></thead>
            <tbody>
              {#each tools.data.tools.filter((x: any) => x.id !== 'help.version') as tl (tl.id)}
                <tr>
                  <td><a class="row-link" href="/tools/{encodeURIComponent(tl.id)}">{toolName(tl.id)}</a><div class="xs subtle mono">{tl.id}</div></td>
                  <td><Status tone={tl.enabled ? (tl.chat ? 'ok' : 'info') : 'neutral'} label={!tl.enabled ? t('tools.state.off') : tl.chat ? t('tools.state.chat') : t('tools.state.command_only')} size="sm" /></td>
                  <td><Segmented size="sm" label={t('room.tools_here')} value={toolState(tl.id)} onchange={(v) => setTool(tl.id, v)} options={[{ value: 'default', label: t('common.default') }, { value: 'on', label: t('common.on') }, { value: 'off', label: t('common.off') }]} /></td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </Card>
  {:else if tab === 'activity'}
    <div class="cols">
      <Card title={t('room.recent_turns')} padded={false}>
        {#if (turns.data?.turns ?? []).length === 0}
          <EmptyState compact pose="think" title={t('home.recent.empty')} />
        {:else}
          <ul class="tl">
            {#each turns.data.turns as tr (tr.id)}
              <li><a href="/turns?id={tr.id}"><span class="ellipsis">{#if tr.body?.message}{tr.body.message}{:else}<span class="muted">{t(tr.body?.body_free ? 'turns.no_text' : 'turns.no_message')}</span>{/if}</span><Status tone={outcomeTone(tr.outcome)} label={t(`outcome.${tr.outcome}`)} size="sm" /><span class="xs muted num nowrap">{relative(tr.at)}</span></a></li>
            {/each}
          </ul>
        {/if}
      </Card>
      <Card title={t('rem.title')} description={t('rem.room_desc')}>
        <RemindersList scope={{ guild_id: g, channel_id: c }} empty={t('rem.room_empty')} />
      </Card>
      <WeeklyUse guild={g} channel={c} lengthHref="/rooms/{encodeURIComponent(g)}/{encodeURIComponent(c)}?tab=behavior" class="wide" />
      <Card title={t('room.ops_log')} padded={false} class="wide">
        {#if (ops.data?.entries ?? ops.data?.log ?? []).length === 0}
          <p class="small muted" style:padding="20px">{t('room.no_ops')}</p>
        {:else}
          <ul class="tl">
            {#each ops.data.entries ?? ops.data.log as e}
              <li><div class="op"><span class="chip">{e.kind}</span><span class="small break">{e.summary}</span><span class="xs muted num nowrap">{datetime(e.created_at)}</span></div></li>
            {/each}
          </ul>
        {/if}
      </Card>
    </div>
  {:else if tab === 'access'}
    <div class="cols">
      <Card title={t('room.perms_title')} description={t('room.perms_desc')}>
        {#if !perms.data || !perms.data.known}
          <div class="callout"><span class="ic"><I.Info size={16} /></span><span>{t('room.perms_unknown')}</span></div>
        {:else}
          <ul class="perms">
            {#each perms.data.required as p}
              {@const miss = perms.data.missing.includes(p)}
              <li><Status tone={miss ? 'danger' : 'ok'} label={miss ? t('room.perm_missing') : t('room.perm_ok')} size="sm" /><span class="small">{t(`perm.${p}`)}</span></li>
            {/each}
          </ul>
          {#if perms.data.missing.length}<p class="small muted">{t('room.perms_fix')}</p>{/if}
          {#if perms.data.recommended?.length}
            <h3 class="small sub">{t('room.perms_recommended')}</h3>
            <ul class="perms">
              {#each perms.data.recommended as p}
                {@const miss = (perms.data.recommended_missing ?? []).includes(p)}
                <li><Status tone={miss ? 'warn' : 'ok'} label={miss ? t('room.perm_missing') : t('room.perm_ok')} size="sm" /><span class="small">{t(`perm.${p}`)}</span>{#if miss}<span class="xs muted">{t(`perm.${p}_why`)}</span>{/if}</li>
              {/each}
            </ul>
          {/if}
        {/if}
      </Card>
      <Card title={t('room.invite_title')} description={t('room.invite_desc')}>
        {#if invite}
          <div class="row"><a href={invite} target="_blank" rel="noopener" class="break small">{invite}</a><CopyButton text={invite} /></div>
        {:else}
          <Button icon={I.Link} onclick={getInvite}>{t('room.invite_make')}</Button>
          {#if inviteErr}<p class="small err">{inviteErr}</p>{/if}
        {/if}
      </Card>
      <Card title={t('room.pause_title')} description={t('room.pause_desc')}>
        <Switch checked={paused === 'channel'} disabled={paused === 'guild'} onchange={setPause} label={t('room.pause_switch')} hint={paused === 'guild' ? t('room.pause_by_server') : ''} />
      </Card>
    </div>
  {/if}
</div>

<Confirm bind:open={goneOpen} danger title={t('connect.gone_title')} body={t('connect.gone_body')} confirmLabel={t('common.remove')} onconfirm={() => gone && detach(gone)} />
<Confirm bind:open={applyAllOpen} title={t('room.watch_apply_title')} body={`${dirty ? t('room.watch_apply_unsaved') + ' ' : ''}${t('room.watch_apply_body', { n: sameGuild.length })}`} confirmLabel={t('room.watch_apply')} onconfirm={applyAlertsToGuild} />

<Dialog bind:open={copyOpen} title={t('room.copy_title')} description={t('room.copy_desc')}>
  <div class="stack">
    {#if dirty}<div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('room.copy_unsaved')}</span></div>{/if}
    <fieldset>
      <legend class="small">{t('room.copy_what')}</legend>
      {#each ['reply', 'alerts', 'memory', 'logging', 'tools'] as k}
        <label class="check"><input type="checkbox" bind:checked={copyWhat[k]} />{t(`room.copy.${k}`)}</label>
      {/each}
    </fieldset>
    <fieldset>
      <legend class="small">{t('room.copy_targets')}</legend>
      {#if others.length === 0}<p class="small muted">{t('room.copy_none')}</p>{/if}
      <div class="targets">
        {#each others as o (o.guild_id + o.id)}
          <label class="check"><input type="checkbox" checked={copyTo.has(`${o.guild_id}:${o.id}`)} onchange={() => toggleCopy(`${o.guild_id}:${o.id}`)} />#{o.name}<span class="xs muted">{guildLabel(o.guild_id)}</span></label>
        {/each}
      </div>
    </fieldset>
  </div>
  {#snippet footer()}
    <Button variant="ghost" onclick={() => (copyOpen = false)}>{t('common.cancel')}</Button>
    <Button variant="primary" loading={copying} disabled={!copyTo.size || !Object.values(copyWhat).some(Boolean)} onclick={copySettings}>{t('room.copy_apply', { n: copyTo.size })}</Button>
  {/snippet}
</Dialog>

<SaveBar count={dirty} saving={saving} onsave={save} onreset={() => (form = JSON.parse(base))} />

<style>
  .ids summary {
    display: list-item; /* keeps the triangle that says it opens */
    width: fit-content;
    min-height: 24px; /* a touch target of at least 24 px (WCAG 2.5.8) */
    line-height: 24px;
    cursor: pointer;
  }
  .ids dl {
    display: grid;
    grid-template-columns: auto minmax(0, 1fr);
    align-items: center;
    gap: 0 var(--s-3);
    margin: var(--s-1) 0 0;
  }
  .ids dd {
    display: flex;
    align-items: center;
    gap: var(--s-1);
    margin: 0;
    overflow-wrap: anywhere;
  }
  .watch-levels {
    margin: 0;
    padding: var(--s-3);
    min-width: 0;
    gap: var(--s-4); /* wider than inside a row: a row's message and suggestions belong to its field */
  }
  .watch-row {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto auto;
    gap: 6px var(--s-2);
    align-items: center;
  }
  .watch-levels ol {
    padding-inline-start: 1.5em;
  }
  .watch-area {
    grid-column: 1 / -1;
    margin: 0;
  }
  .watch-area:empty {
    margin-top: -6px; /* nothing to say: no gap either */
  }
  .meant {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    align-items: center;
  }
  .warn-text {
    display: flex;
    gap: 4px;
    align-items: baseline;
    color: var(--warn);
  }
  .warn-text > :global(svg) {
    flex: none;
  }
  .panel {
    margin-top: var(--s-4);
  }
  .perms {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    gap: 8px;
  }
  .perms li {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 10px;
  }
  .sub {
    margin-top: var(--s-4);
    margin-bottom: var(--s-2);
  }
  .threadwarn {
    margin-bottom: var(--s-4);
    align-items: center;
    flex-wrap: wrap;
  }
  .threadwarn > span:nth-child(2) {
    flex: 1 1 260px;
  }
  /* two columns; a wide card, and an odd last one, takes the whole row instead of leaving half of it empty */
  .cols {
    display: grid;
    gap: var(--s-4);
    grid-template-columns: minmax(0, 1fr);
  }
  @media (min-width: 1000px) {
    .cols {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
    .cols > :global(.wide),
    .cols > :global(:last-child:nth-child(odd)) {
      grid-column: 1 / -1;
    }
  }
  .tl {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .tl a,
  .op {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto auto;
    align-items: center;
    gap: var(--s-3);
    padding: 10px var(--pad-card);
    color: var(--text);
    text-decoration: none;
  }
  .op {
    grid-template-columns: auto minmax(0, 1fr) auto;
  }
  .mem {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    gap: 4px;
  }
  .mem li {
    display: flex;
    align-items: center;
    gap: var(--s-2);
    padding: 8px 10px;
    border-radius: var(--r);
    background: var(--surface-2);
  }
  .mem li.own {
    background: none;
    box-shadow: inset 0 0 0 1px var(--border);
  }
  .mi {
    flex: none;
    display: inline-flex;
    color: var(--text-muted);
  }
  .ml {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
  }
  .ml a {
    color: var(--text);
    text-decoration: none;
  }
  .stale {
    color: var(--danger);
  }
  .menu {
    list-style: none;
    margin: 0;
    padding: 4px 0;
    max-height: 300px;
    overflow: auto;
  }
  .menu button {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    padding: 8px 10px;
    border: 0;
    border-radius: var(--r);
    background: none;
    color: var(--text);
    text-align: start;
    cursor: pointer;
  }
  .menu button:hover {
    background: var(--surface-2);
  }
  .tl a:hover {
    background: var(--surface-2);
  }
  .err {
    color: var(--danger);
    margin-top: 8px;
  }
  .pre {
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }
  .style summary {
    cursor: pointer;
    color: var(--text-muted);
  }
  .style p {
    margin: 8px 0;
    max-height: 180px;
    overflow: auto;
  }
  .tries {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    gap: var(--s-3);
  }
  .tries .q {
    display: flex;
    align-items: center;
    gap: 6px;
    margin: 0 0 6px;
    color: var(--text-muted);
  }
  .answers {
    display: grid;
    gap: var(--s-2);
  }
  .answers.two {
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr));
  }
  .ans {
    display: grid;
    gap: 4px;
    padding: 10px 12px;
    border-radius: var(--r);
    background: var(--surface-2);
    min-width: 0;
  }
  .ans p {
    margin: 0;
  }
  fieldset {
    border: 0;
    margin: 0;
    padding: 0;
    display: grid;
    gap: 6px;
  }
  legend {
    margin-bottom: 6px;
    font-weight: 600;
  }
  .check {
    display: flex;
    align-items: center;
    gap: 8px;
  }
  .targets {
    display: grid;
    gap: 6px;
    max-height: 260px;
    overflow: auto;
  }
</style>
