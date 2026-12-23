<script lang="ts">
  import { untrack } from 'svelte'
  import { outcomeColor, outcomeTone } from '../lib/outcomes'
  import { t, toolName } from '../lib/i18n.svelte'
  import { scrollable } from '../lib/scrollable'
  import { call } from '../lib/api.svelte'
  import { route, setQuery } from '../lib/router.svelte'
  import { onLive } from '../lib/live.svelte'
  import { latest } from '../lib/seqload'
  import { resource } from '../lib/resource.svelte'
  import { mergeNewest, withFresh, turnViews } from '../lib/turnlist'
  import { toast } from '../lib/toast.svelte'
  import { usd, ms, relative } from '../lib/format'
  import PageHeader from '../components/PageHeader.svelte'
  import Card from '../components/Card.svelte'
  import Status from '../components/Status.svelte'
  import Select from '../components/Select.svelte'
  import Button from '../components/Button.svelte'
  import Segmented from '../components/Segmented.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import LoadState from '../components/LoadState.svelte'
  import Dialog from '../components/Dialog.svelte'
  import TurnDetail from '../components/TurnDetail.svelte'
  import FeedbackSummary from '../components/FeedbackSummary.svelte'
  import OperatorMarks from '../components/OperatorMarks.svelte'
  import * as I from '../lib/icons'
  import { useRooms } from '../lib/rooms.svelte'
  const names = useRooms()

  // turns per request, and the list length from which only the rows in view are drawn
  const PAGE_SIZE = 50
  const VIRTUAL_FROM = 120
  // rows drawn above and below the view, and how many rows before the end the next page is asked for
  const OVERSCAN_ROWS = 12
  const LOAD_AHEAD_ROWS = 8
  // height used until a drawn row can be measured (the stylesheet fixes rows of a virtual list to this height)
  const FALLBACK_ROW_PX = 56

  // the filters are in the address, so a number on another page can link to the conversations behind it
  const DAYS = ['7', '30', '90']
  const asked = () => {
    const q = (k: string) => route.query.get(k) ?? ''
    return {
      outcome: q('outcome'), tool: q('tools') === '1' ? ANY_TOOL : q('tool'), channel: q('channel'), lab: (q('lab') === 'only' ? 'only' : 'false') as 'false' | 'only',
      view: q('view') in turnViews ? q('view') : '', days: DAYS.includes(q('days')) ? q('days') : '',
    }
  }
  const ANY_TOOL = '*'
  let f = $state(asked())
  // the room filter lists rooms by name, grouped by server; a channel id from the address that is not listed stays selectable
  const channelOptions = $derived.by(() => {
    const opts = [{ value: '', label: t('turns.all_channels') }] as { value: string; label: string; group?: string }[]
    for (const r of names.items) if (r.kind === 'discord') opts.push({ value: r.key.split(':')[2], label: r.label, group: r.server })
    if (f.channel && !opts.some((o) => o.value === f.channel)) opts.push({ value: f.channel, label: names.channel('', f.channel).label })
    return opts
  })
  // what people did after the answer; calling again soon is left out here, because most of that is talk that goes on
  const signalsOf = (tr: any) => Object.keys(tr.implicit ?? {}).filter((k) => k !== 'recall' || f.view === 'recall')
  const roomOf = (tr: any) => (tr.channel_name ? names.channel(tr.channel_name, tr.channel_id).label : names.name(`discord:${tr.guild_id}:${tr.channel_id}`).label)
  const toolList = resource<any>('tools.list', () => ({}), { live: ['config'] })
  const toolOptions = $derived.by(() => {
    const opts = ((toolList.data?.tools ?? []) as { id: string }[]).map((x) => ({ value: x.id, label: toolName(x.id) })).sort((a, b) => a.label.localeCompare(b.label))
    if (f.tool && f.tool !== ANY_TOOL && !opts.some((o) => o.value === f.tool)) opts.push({ value: f.tool, label: toolName(f.tool) })
    return [{ value: '', label: t('turns.all_tools') }, { value: ANY_TOOL, label: t('turns.tools_only') }, ...opts]
  })
  const viewLabel = (v: string) => t(turnViews[v].input.signal ? `turns.implicit.${v}` : turnViews[v].input.mark ? `turns.mark.${v}` : turnViews[v].input.kind ? `turns.kind.${v}` : `turns.view.${v}`)
  const viewOptions = $derived([{ value: '', label: t('turns.view.all') }, ...Object.entries(turnViews).map(([v, x]) => ({ value: v, label: viewLabel(v), group: t(`turns.view.group.${x.group}`) }))])
  const daysAgo = (n: number) => new Date(Date.now() - n * 86400e3).toISOString()
  const filters = () => ({
    outcome: f.outcome, tool: f.tool === ANY_TOOL ? '' : f.tool, tools_only: f.tool === ANY_TOOL, channel_id: f.channel, lab: f.lab,
    ...(turnViews[f.view]?.input ?? {}), ...(f.days ? { since: daysAgo(Number(f.days)) } : {}),
  })
  // where a narrowed list begins: what the address asks for, or the server's own limit for a search of every row
  let since = $state('')
  const daysSince = (iso: string) => Math.max(1, Math.round((Date.now() - Date.parse(iso)) / 86400e3))
  const narrowed = $derived(!!(f.view || f.outcome || f.tool || f.channel || f.days))
  const showAll = () => (f = { ...f, view: '', outcome: '', tool: '', channel: '', days: '' })
  // a random draw of one kind of answers to mark (turns.sample); null while the list is the plain history
  const SAMPLE = 30
  const KINDS = ['search', 'memory', 'unchecked', 'any']
  let sample = $state<{ pool: number; kind: string } | null>(null)
  let turns = $state<any[]>([])
  let next = $state<string | undefined>()
  // the list leaves out a room whose edited or deleted message the database still holds in its old words
  let heldBack = $state(false)
  let loading = $state(true)
  let loadError = $state<{ message: string } | undefined>()
  // the first page failing is a load error (not an empty list); LoadState shows it with a retry button
  const firstPage = {
    get data() {
      return loading || loadError ? undefined : turns
    },
    get error() {
      return loadError
    },
    refresh: () => load(),
  }
  let selected = $state<any>(null)
  // the call ledgers of the selected turn (model calls, tool calls, delivery)
  let ledger = $state<any>(null)
  let wide = $state(true)
  let roomy = $state(window.matchMedia('(min-width: 641px)').matches)
  let sheetOpen = $state(false)

  // the list and the random draw share one slot: a filter changed (or a draw made) while an older request is
  // away must not get that request's rows drawn over the new ones
  const lists = latest()
  async function load(more = false) {
    const live = lists.start()
    loading = !more
    loadError = undefined
    if (!more) forgetNew()
    const asked = filters()
    const r = await call('turns.list', { ...asked, limit: PAGE_SIZE, before: more ? next : undefined })
    if (!live()) return
    loading = false
    if (!r.ok) {
      if (more) toast('error', t('load.failed'), r.error?.message)
      else loadError = r.error
      return
    }
    turns = more ? [...turns, ...r.output.turns] : r.output.turns
    next = r.output.next_before
    heldBack = !!r.output.held_back || (more && heldBack)
    if (!more) since = String((asked as any).since ?? r.output.since ?? '')
    if (behind) void newest()
  }

  // New conversations come in while the list is read. They go in at once when nobody is at the list; for a reader further
  // down, or about to open a row, they wait behind a button, because the rows would move under the reader's hand.
  let waiting = $state<any[]>([])
  let waitingNext: string | undefined
  let gap = $state(false) // the waiting rows are a new list, not an addition (mergeNewest)
  let behind = false // something happened while a list was being fetched
  const touched = new Set<string>() // marked by the reader in this list: they stay in it although they may match no more
  const tops = latest()
  function forgetNew() {
    waiting = []
    gap = false
    behind = false
    touched.clear()
    tops.cancel()
  }
  async function newest() {
    if (sample) return
    if (loading) return void (behind = true)
    if (loadError) return void load()
    behind = false
    const live = tops.start()
    const r = await call('turns.list', { ...filters(), limit: PAGE_SIZE })
    if (!live() || !r.ok) return // the list on the screen stays; the next conversation asks again
    const m = mergeNewest(turns, r.output.turns as any[], !!r.output.next_before, touched)
    turns = m.rows
    waiting = m.fresh
    gap = m.gap
    waitingNext = r.output.next_before
    heldBack = !!r.output.held_back
    if (!scroller || (scroller.scrollTop < 4 && !scroller.matches(':hover, :focus-within'))) showNew()
  }
  function showNew() {
    if (gap) next = waitingNext
    turns = gap ? waiting : withFresh(turns, waiting)
    waiting = []
    gap = false
  }
  function goToNew() {
    showNew()
    scroller?.scrollTo({ top: 0 })
    scroller?.focus({ preventScroll: true })
  }
  // the turn being fetched: the effect below calls open() again when the URL changes, and setQuery changes it
  let opening = ''
  async function open(id: string) {
    if (opening === id) return
    opening = id
    setQuery({ id })
    const r = await call('turns.get', { id })
    if (opening !== id) return // a newer open took over
    opening = ''
    if (r.ok) {
      selected = r.output.turn
      ledger = r.output.ledger ?? null
      if (!wide) sheetOpen = true
    }
  }
  async function drawSample(kind = KINDS.includes(f.view) ? f.view : (sample?.kind ?? KINDS[0])) {
    const live = lists.start()
    loading = true
    loadError = undefined
    forgetNew()
    const r = await call('turns.sample', { n: SAMPLE, lab: f.lab, kind })
    if (!live()) return
    loading = false
    if (!r.ok) {
      toast('error', t('turns.sample.failed'), r.error?.message)
      return
    }
    turns = r.output.turns
    next = undefined
    heldBack = false
    sample = { pool: r.output.pool, kind }
    selected = null
    setQuery({ id: null })
  }
  function backToList() {
    sample = null
    void load()
  }
  // the operator's verdict was saved: show it in the list and the open turn; in a draw, go on to the next unmarked turn
  function marked(id: string, mark: string) {
    touched.add(id)
    if (selected?.id === id) selected = { ...selected, mark }
    turns = turns.map((x) => (x.id === id ? { ...x, mark } : x))
    const following = sample && mark && selected?.id === id ? turns.find((x) => !x.mark && x.id !== id) : undefined
    if (following) void open(following.id)
  }
  const sampled = $derived(turns.filter((x) => x.mark).length)
  // a link to this page while it is open, or the browser's back button: the address has other filters
  $effect(() => {
    void route.seq
    untrack(() => {
      if (route.path !== '/turns') return
      const now = asked()
      if (JSON.stringify(now) !== JSON.stringify(f)) f = now
    })
  })
  $effect(() => {
    const { outcome, tool, channel, lab, view, days } = f
    untrack(() => {
      if (route.path !== '/turns') return
      setQuery({ outcome, tool: tool === ANY_TOOL ? null : tool, tools: tool === ANY_TOOL ? '1' : null, channel, lab: lab === 'false' ? null : lab, view, days })
      sample = null
      void load()
    })
  })
  $effect(() => onLive(['turn'], () => void newest()))
  $effect(() => {
    const id = route.query.get('id')
    if (id && selected?.id !== id && opening !== id) void open(id)
  })
  $effect(() => {
    const split = window.matchMedia('(min-width: 1280px)')
    const desk = window.matchMedia('(min-width: 641px)')
    const resized = () => {
      wide = split.matches
      roomy = desk.matches
    }
    resized()
    for (const mq of [split, desk]) mq.addEventListener('change', resized)
    return () => {
      for (const mq of [split, desk]) mq.removeEventListener('change', resized)
    }
  })
  // long lists render only the rows in view (fixed row height) and load more near the end
  let rowPx = $state(FALLBACK_ROW_PX)
  let scroller: HTMLDivElement | undefined = $state()
  let scrollTop = $state(0)
  let viewH = $state(640)
  const virtual = $derived(turns.length > VIRTUAL_FROM)
  const start = $derived(virtual ? Math.max(0, Math.floor(scrollTop / rowPx) - OVERSCAN_ROWS) : 0)
  const end = $derived(virtual ? Math.min(turns.length, Math.ceil((scrollTop + viewH) / rowPx) + OVERSCAN_ROWS) : turns.length)
  const rows = $derived(turns.slice(start, end))
  // the row height comes from what is drawn, so the spacer rows stay right if the stylesheet changes it
  $effect(() => {
    if (!virtual || !scroller) return
    void rows
    const h = scroller.querySelector<HTMLElement>('tbody tr:not([aria-hidden])')?.offsetHeight ?? 0
    if (h > 0 && h !== rowPx) rowPx = h
  })
  let loadingMore = false
  async function onscroll() {
    if (!scroller) return
    scrollTop = scroller.scrollTop
    viewH = scroller.clientHeight
    if (next && !loadingMore && scroller.scrollTop + scroller.clientHeight > scroller.scrollHeight - rowPx * LOAD_AHEAD_ROWS) {
      loadingMore = true
      await load(true)
      loadingMore = false
    }
  }
</script>

<PageHeader title={t('turns.title')} description={t('turns.desc')} />

<!-- folded away on a phone, where the list would begin a screen further down -->
<details class="sums" open={roomy}>
  <summary class="small">{t('turns.sums')}</summary>
  <FeedbackSummary />
  <OperatorMarks />
</details>

<div class="filters">
  <Segmented label={t('turns.source')} bind:value={f.lab} options={[{ value: 'false', label: t('turns.live') }, { value: 'only', label: t('turns.lab') }]} />
  <div class="f"><Select aria-label={t('turns.view')} bind:value={f.view} options={viewOptions} /></div>
  <div class="f"><Select aria-label={t('turns.outcome')} bind:value={f.outcome} options={[{ value: '', label: t('turns.all_outcomes') }, ...['answered', 'silent', 'not_addressed', 'reacted', 'no_vision', 'limited', 'budget', 'paused', 'disabled', 'canceled', 'error'].map((v) => ({ value: v, label: t(`outcome.${v}`) }))]} /></div>
  <div class="f"><Select aria-label={t('turns.tool')} bind:value={f.tool} options={toolOptions} /></div>
  <div class="f"><Select aria-label={t('turns.channel')} bind:value={f.channel} options={channelOptions} /></div>
  <Button variant="secondary" icon={I.Shuffle} title={t('turns.sample.hint')} onclick={() => drawSample()}>{t('turns.sample.draw', { n: SAMPLE })}</Button>
</div>

<div class="split" class:has-detail={!!selected && wide}>
  <Card padded={false}>
    {#if sample && !loading}
      <div class="bar" role="status">
        <span class="small">{t('turns.sample.banner', { n: turns.length, pool: sample.pool })}</span>
        <span class="small muted num">{t('turns.sample.progress', { done: sampled, n: turns.length })}</span>
        <span class="spacer"></span>
        <div class="kind"><Select aria-label={t('turns.sample.kind')} value={sample.kind} onchange={(e) => drawSample(e.currentTarget.value)} options={KINDS.map((k) => ({ value: k, label: t(`turns.kind.${k}`) }))} /></div>
        <Button size="sm" variant="ghost" icon={I.Shuffle} onclick={() => drawSample(sample?.kind)}>{t('turns.sample.again')}</Button>
        <Button size="sm" variant="ghost" onclick={backToList}>{t('turns.sample.back')}</Button>
      </div>
    {:else if narrowed}
      <div class="bar narrowed">
        <span class="small">{since ? t('turns.narrowed_days', { n: daysSince(since) }) : t('turns.narrowed')}{#if turnViews[f.view]?.hint}{' '}<span class="muted">{t(`turns.view_hint.${f.view}`)}</span>{/if}</span>
        <Button size="sm" variant="ghost" onclick={showAll}>{t('turns.show_all')}</Button>
      </div>
    {/if}
    {#if heldBack && !loading}<div class="callout warn held"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('turns.held_back')}</span></div>{/if}
    {#if loading || loadError}
      <div style:padding="20px"><LoadState res={firstPage}><Skeleton lines={8} height={18} /></LoadState></div>
    {:else if turns.length === 0}
      {#if sample}
        <EmptyState pose="think" title={t('turns.sample.empty')} />
      {:else if narrowed}
        <EmptyState pose="think" title={t('turns.empty')}><Button onclick={showAll}>{t('turns.show_all')}</Button></EmptyState>
      {:else}
        <EmptyState pose="think" title={t('turns.none_yet')} description={t('turns.empty_body')}><Button href="/lab" icon={I.FlaskConical}>{t('home.test_chat')}</Button></EmptyState>
      {/if}
    {:else}
      <span class="sr-only" role="status">{waiting.length ? t('turns.new_waiting') : ''}</span>
      <div class="listwrap">
      {#if waiting.length}<div class="fresh"><Button size="sm" variant="secondary" icon={I.ArrowUp} onclick={goToNew}>{t('turns.new_count', { n: gap ? `${PAGE_SIZE}+` : waiting.length })}</Button></div>{/if}
      <div use:scrollable class="table-scroll list" bind:this={scroller} {onscroll} class:virtual>
        <table class="table" aria-rowcount={turns.length + 1}>
          <thead><tr><th>{t('turns.col.time')}</th><th>{t('turns.col.message')}</th><th class="w x">{t('turns.col.tools')}</th><th class="r w x">{t('turns.col.evidence')}</th><th class="r w">{t('turns.col.latency')}</th><th class="r w x">{t('turns.col.cost')}</th><th class="w">{t('turns.col.outcome')}</th></tr></thead>
          <tbody>
            {#if start > 0}<tr aria-hidden="true" style:height="{start * rowPx}px"><td colspan="7"></td></tr>{/if}
            {#each rows as tr, i (tr.id)}
              <tr class="clickable" class:selected={selected?.id === tr.id} aria-rowindex={start + i + 2}>
                <td class="nowrap num muted">{relative(tr.at)}</td>
                <td class="msgcell"><a class="row-link ellipsis" href="/turns?id={tr.id}" onclick={(e) => { e.preventDefault(); open(tr.id) }}>{#if tr.body?.message}{tr.body.message}{:else}<span class="no-text">{t(tr.body?.body_free ? 'turns.no_text' : 'turns.no_message')}</span>{/if}</a><div class="xs subtle ellipsis" title={tr.channel_id}>{#if tr.mark}<span class="mk {tr.mark}" title={t('turns.mark.title')}>{t(`turns.mark.${tr.mark}`)}</span>{' · '}{/if}{#each signalsOf(tr) as k (k)}<span class:sig={k === 'correction' || k === 'retag'} title={t('turns.implicit_title')}>{t(`turns.implicit.${k}`)}</span>{' · '}{/each}<span class="m-only"><span class="dot" style:background={outcomeColor(tr.outcome)}></span>{`${t(`outcome.${tr.outcome}`)} · ${ms(tr.latency_ms)} · `}</span>{roomOf(tr)}{#if tr.body?.speaker}{` · ${tr.body.speaker}`}{/if}{#if tr.body?.name_call?.decision}{` · ${t(`turns.name_call.${tr.body.name_call.decision}`)}`}{/if}</div></td>
                <td class="w x">{#each tr.tools as tl}<span class="chip">{toolName(tl)}</span> {/each}</td>
                <td class="r num w x">{tr.hits || ''}</td>
                <td class="r num nowrap w">{ms(tr.latency_ms)}{#if tr.first_ms && tr.latency_ms - tr.first_ms >= 1000}<div class="xs subtle">{t('turns.first_message', { time: ms(tr.first_ms) })}</div>{/if}</td>
                <td class="r num nowrap w x">{usd(tr.cost_usd)}</td>
                <td class="w"><Status tone={outcomeTone(tr.outcome)} label={t(`outcome.${tr.outcome}`)} size="sm" />{#if tr.feedback}<span class="fb xs num" title={t('turns.feedback_title')}>{#if tr.feedback.good}<span>👍 {tr.feedback.good}</span>{/if}{#if tr.feedback.bad}<span class="bad">👎 {tr.feedback.bad}</span>{/if}</span>{/if}</td>
              </tr>
            {/each}
            {#if end < turns.length}<tr aria-hidden="true" style:height="{(turns.length - end) * rowPx}px"><td colspan="7"></td></tr>{/if}
          </tbody>
        </table>
      </div>
      </div>
      {#if virtual}<p class="xs muted count">{t('turns.showing', { n: turns.length })}</p>{/if}
      {#if next}<div class="more"><Button variant="ghost" onclick={() => load(true)}>{t('common.load_more')}</Button></div>{/if}
    {/if}
  </Card>
  {#if selected && wide}
    <div class="detail"><Card title={t('turns.detail')}>{#snippet actions()}<Button size="sm" variant="ghost" icon={I.X} onclick={() => { selected = null; setQuery({ id: null }) }}>{t('common.close')}</Button>{/snippet}<TurnDetail turn={selected} {ledger} onmark={marked} /></Card></div>
  {/if}
</div>
{#if selected && !wide}
  <Dialog bind:open={sheetOpen} title={t('turns.detail')} size="lg" onclose={() => setQuery({ id: null })}><TurnDetail turn={selected} {ledger} onmark={marked} /></Dialog>
{/if}

<style>
  .no-text {
    color: var(--text-muted);
    font-style: italic;
  }
  .fb {
    display: inline-flex;
    gap: 6px;
    margin-inline-start: 6px;
    color: var(--text-muted);
  }
  .fb .bad {
    color: var(--danger);
  }
  .mk {
    font-weight: 600;
    color: var(--ok);
  }
  .mk.wrong {
    color: var(--danger);
  }
  .mk.stale {
    color: var(--warn);
  }
  .held {
    margin: var(--s-3);
  }
  .sig {
    color: var(--warn);
  }
  .listwrap {
    position: relative;
  }
  /* over the first rows: the list keeps its place when the button comes and goes */
  .fresh {
    position: absolute;
    z-index: 2;
    inset-inline: 0;
    top: 44px;
    display: flex;
    justify-content: center;
    pointer-events: none;
  }
  .fresh :global(.btn) {
    pointer-events: auto;
    box-shadow: var(--shadow-pop);
  }
  .kind {
    flex: 0 1 220px;
  }
  .bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--s-2) var(--s-3);
    padding: var(--s-3) var(--pad-card);
    border-bottom: 1px solid var(--border);
  }
  .filters {
    display: flex;
    gap: var(--s-3);
    flex-wrap: wrap;
    align-items: center;
    margin-bottom: var(--s-4);
  }
  .f {
    flex: 1 1 170px;
    max-width: 240px;
  }
  .sums > summary {
    display: none;
  }
  .narrowed {
    flex-wrap: nowrap;
    justify-content: space-between;
  }
  .narrowed > :global(.btn) {
    flex: none;
  }
  /* beside an open conversation, which shows these */
  .has-detail .list :global(.x) {
    display: none;
  }
  .msgcell {
    max-width: 420px;
  }
  .m-only {
    display: none;
  }
  .dot {
    display: inline-block;
    width: 7px;
    height: 7px;
    margin-inline-end: 4px;
    border-radius: 50%;
    vertical-align: 1px;
  }
  /* a phone shows time and message, with the outcome and time taken under the message */
  @media (max-width: 640px) {
    .list :global(.w) {
      display: none;
    }
    .m-only {
      display: inline;
    }
    .msgcell {
      max-width: calc(100vw - 150px);
    }
    .f {
      flex: 1 1 140px;
      max-width: none;
    }
    .sums {
      margin-bottom: var(--s-4);
    }
    .sums > summary {
      display: list-item;
      cursor: pointer;
      padding: 6px 0;
    }
    .sums[open] > summary {
      margin-bottom: var(--s-2);
    }
  }
  .msgcell .row-link {
    display: block;
  }
  .list {
    max-height: calc(100dvh - 250px);
    overflow-y: auto;
  }
  .list :global(thead th) {
    position: sticky;
    top: 0;
    z-index: 1;
    background: var(--surface);
  }
  .list.virtual :global(tbody tr:not([aria-hidden])) {
    height: 56px;
  }
  .count {
    padding: 8px var(--pad-card) 0;
  }
  .more {
    display: flex;
    justify-content: center;
    padding: var(--s-3);
  }
</style>
