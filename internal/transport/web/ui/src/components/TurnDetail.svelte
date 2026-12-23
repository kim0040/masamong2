<script lang="ts">
  import { outcomeTone } from '../lib/outcomes'
  import { shownIn } from '../lib/evidence'
  import { t, toolName, has } from '../lib/i18n.svelte'
  import { usd, ms, num, datetime } from '../lib/format'
  import Status from './Status.svelte'
  import Button from './Button.svelte'
  import JsonView from './JsonView.svelte'
  import TimingBars from './TimingBars.svelte'
  import { timingOf, timingLabel } from '../lib/timing'
  import TurnMark from './TurnMark.svelte'
  import MemoryReview from './MemoryReview.svelte'
  import { basisOf } from '../lib/basis'
  import { can } from '../lib/api.svelte'
  import * as I from '../lib/icons'
  import { useRooms } from '../lib/rooms.svelte'
  const names = useRooms()
  // One turn as a timeline: message → decision → tools → evidence → answer.
  let { turn, ledger = null, onmark }: { turn: any; ledger?: any; onmark?: (id: string, mark: string) => void } = $props()
  const b = $derived(turn.body ?? {})
  const tools = $derived((b.tools ?? []) as { tool: string; ok: boolean; status?: string; error?: string; data?: any }[])
  const hits = $derived((b.hits ?? []) as any[])
  const basis = $derived(basisOf(turn))
  const roomParts = (r: { episodes: number; topics: number; people: number }) => (['episodes', 'topics', 'people'] as const).filter((k) => r[k]).map((k) => t(`turns.basis.${k}`, { n: r[k] })).join(', ')
  // what the operator says about a piece of memory while the turn is open; the record itself comes from the server
  let review = $state<MemoryReview>()
  let said = $state<Record<string, { kind: string; note: string }>>({})
  $effect(() => {
    void turn.id
    said = {}
  })
  const plan = $derived((b.plan ?? []) as { tool_name: string; parameters?: any; state?: string }[])
  // body-free call records written next to the turn (model calls, tool calls, Discord delivery)
  const llm = $derived((ledger?.llm_calls ?? []) as any[])
  const toolCalls = $derived((ledger?.tool_calls ?? []) as any[])
  const deliveries = $derived((ledger?.delivery ?? []) as any[])
  // how the room's conversation was chosen for this reply: counts and reasons only
  const attribution = $derived((b.context?.attribution ?? {}) as Record<string, any>)
  const reasons = $derived(Object.entries((attribution.reasons ?? {}) as Record<string, number>))
  // a stored code as a plain word: its translation, else the code with spaces for underscores
  const code = (prefix: string, v: string) => (has(`${prefix}.${v}`) ? t(`${prefix}.${v}`) : String(v).replace(/_/g, ' '))
  const argLine = (params: Record<string, unknown>) => Object.entries(params).map(([k, v]) => `${k}: ${typeof v === 'object' ? JSON.stringify(v) : v}`).join(' · ')
  const cls = (c: string) => (c ? t(`turns.class.${c}`) : '')
  // what the turn did with the pictures it was called with (chat.vision): body-free mode and reasons
  function visionLine(v: { mode: string; images?: number; model?: string; skipped?: string[] }) {
    const why = [...new Set(v.skipped ?? [])].map((r) => t(`turns.vision.reason.${r}`)).join(', ')
    const head = v.mode === 'native' ? t('turns.vision.native', { n: v.images ?? 0 }) : v.mode === 'described' ? t('turns.vision.described', { n: v.images ?? 0, model: v.model ?? '' }) : t('turns.vision.skipped')
    return why ? `${head} · ${why}` : head
  }
  // where the time went, from the person's last message on
  const time = $derived(timingOf(b, turn.latency_ms))
  const timeLine = $derived.by(() => {
    if (!time) return ''
    // the list and the header count from when the turn began; this line counts from the person's last message
    const parts = time.first ? [time.hold >= 500 ? t('timing.first_held', { ms: ms(time.first), hold: ms(time.hold) }) : t('timing.first', { ms: ms(time.first) })] : []
    if (time.longest) parts.push(t('timing.longest', { step: timingLabel(time.longest.name, t, has, toolName), ms: ms(time.longest.end - time.longest.start) }))
    if (time.waitedOn) parts.push(t(`timing.waited.${time.waitedOn}`))
    return parts.join(' ')
  })
  const tokens = (c: any) => {
    const cached = Number(c.cached_tokens ?? 0)
    const line = t('turns.calls.tokens', { in: num(c.prompt_tokens), out: num(c.completion_tokens) })
    return cached > 0 ? `${line} · ${t('turns.calls.cached', { n: num(cached), pct: Math.round((100 * cached) / Math.max(1, c.prompt_tokens)) })}` : line
  }
  const tone = $derived(outcomeTone(turn.outcome))
  const labHref = $derived(`/lab?guild=${encodeURIComponent(turn.guild_id)}&channel=${encodeURIComponent(turn.channel_id)}&q=${encodeURIComponent(b.message ?? '')}`)
</script>

<article class="td">
  <header>
    <Status tone={tone as any} label={t(`outcome.${turn.outcome}`)} />
    <span class="small muted num">{datetime(turn.at, true)}</span>
    {#if turn.lab}<span class="chip">{t('turns.lab')}</span>{/if}
    {#if turn.feedback}<span class="chip" title={t('turns.feedback_title')}>{#if turn.feedback.good}👍 {turn.feedback.good} {/if}{#if turn.feedback.bad}👎 {turn.feedback.bad}{/if}{#if turn.feedback.reasons?.length} · {turn.feedback.reasons.map((r: string) => t(`turns.feedback_reason.${r}`)).join(', ')}{/if}</span>{/if}
    {#if turn.implicit && Object.keys(turn.implicit).length}<span class="chip auto" title={t('turns.implicit_title')}>{t('turns.implicit_label')} · {Object.entries(turn.implicit).map(([k, n]) => t(`turns.implicit.${k}`) + (Number(n) > 1 ? ` ×${n}` : '')).join(', ')}</span>{/if}
    <span class="spacer"></span>
    <span class="small num">{ms(turn.latency_ms)} · {usd(turn.cost_usd)}</span>
  </header>

  {#if b.body_free}<p class="small muted">{t(`turns.body_free.${b.body_free}`)}</p>{/if}
  {#if b.held_back}<p class="small">{t('turns.change_pending')}</p>{/if}
  {#if b.name_call?.decision}<p class="small">{t('turns.name_call_line', { decision: t(`turns.name_call.${b.name_call.decision}`) })}{#if b.name_call.tone} · {t(`turns.tone.${b.name_call.tone}`)}{/if}</p>{/if}

  {#if time}
    <details class="time">
      <summary><span class="small">{timeLine}</span></summary>
      <TimingBars {time} />
    </details>
  {/if}

  <ol class="tl">
    <li>
      <span class="dot"><I.MessageSquareText size={14} aria-hidden="true" /></span>
      <div><h3>{t('turns.step.message')}</h3><p class="speaker small muted">{b.speaker} · <a href="/rooms/{turn.guild_id}/{turn.channel_id}">{names.name(`discord:${turn.guild_id}:${turn.channel_id}`).label}</a></p><p class="msg">{#if b.message}{b.message}{:else}<span class="muted">{t(b.body_free ? 'turns.no_text' : 'turns.no_message')}</span>{/if}</p>{#if b.held_messages > 1 && turn.outcome === 'answered'}<p class="xs muted">{t('turns.held_messages', { n: b.held_messages })}</p>{/if}{#if b.vision}<p class="xs muted">{visionLine(b.vision)}</p>{/if}</div>
    </li>
    <li>
      <span class="dot"><I.Sparkles size={14} aria-hidden="true" /></span>
      <div>
        <h3>{t('turns.step.decision')}</h3>
        <p class="small">{t('turns.memory_state', { state: t(`memstate.${b.memory_state ?? 'unknown'}`) })}{b.ranking ? ` · ${t('turns.ranking', { mode: has(`lab.rank.${b.ranking}`) ? t(`lab.rank.${b.ranking}`) : b.ranking })}` : ''}</p>
        {#if b.memory_error}<p class="small err">{code('turns.memory_error', b.memory_error)}</p>{:else if b.rerank_error}<p class="small muted">{t('turns.rerank_error')}</p>{/if}
        {#if attribution.mode}
          <p class="small">{t('turns.ctx.mode', { mode: t(`turns.ctx.mode.${attribution.mode}`) })} · {t('turns.ctx.counts', { included: attribution.included ?? 0, excluded: attribution.excluded ?? 0, candidates: attribution.candidates ?? 0, referenced: attribution.referenced ?? 0 })}</p>
          {#if reasons.length}<p class="xs muted">{#each reasons as [why, n]}<span class="chip">{code('turns.ctx.why', why)} ×{n}</span> {/each}</p>{/if}
        {/if}
        {#if plan.length}<ul class="plan">{#each plan as p}<li><strong>{toolName(p.tool_name)}</strong>{#if p.state}<span class="chip">{code('turns.plan_state', p.state)}</span>{/if}{#if p.parameters && Object.keys(p.parameters).length}<span class="small muted break"> {argLine(p.parameters)}</span>{/if}</li>{/each}</ul>{/if}
      </div>
    </li>
    {#if tools.length}
      <li>
        <span class="dot"><I.Wrench size={14} aria-hidden="true" /></span>
        <div>
          <h3>{t('turns.step.tools')}</h3>
          <ul class="tools">
            {#each tools as tr}
              <li><Status tone={tr.ok ? 'ok' : 'danger'} label={toolName(tr.tool)} size="sm" />{#if tr.error}<span class="small err break">{tr.error}</span>{:else if tr.status}<span class="small muted">{code('turns.tool_status', tr.status)}</span>{/if}</li>
            {/each}
          </ul>
        </div>
      </li>
    {/if}
    {#if hits.length || basis?.bare || basis?.room}
      <li>
        <span class="dot"><I.Brain size={14} aria-hidden="true" /></span>
        <div>
          <h3>{hits.length ? t('turns.step.evidence', { n: hits.length }) : t('turns.step.basis')}</h3>
          {#if basis?.bare}<p class="small">{t('turns.basis.bare')} {t(`turns.basis.memory.${basis.memory}`)} {t(`turns.basis.tools.${basis.tools}`)}</p>{/if}
          {#if basis?.room}<p class="small muted">{t('turns.basis.room', { parts: roomParts(basis.room) })}</p>{/if}
          <ul class="hits">
            {#each hits as h, i}
              {@const note = said[h.doc_id] ?? h.review}
              <li>
                <div class="row xs muted"><span class="chip">#{h.rank}</span>{h.room} · {h.date}{h.speakers?.length ? ` · ${h.speakers.join(', ')}` : ''}<span class="spacer"></span>{#if h.rerank_score !== undefined}<span class="num">rerank {h.rerank_score.toFixed(3)}</span>{/if}<span class="num">cos {(h.dense_cos ?? 0).toFixed(3)}</span></div>
                {#if h.summary}<p class="small sum">{h.summary}</p>{/if}
                {#if shownIn(hits, i)}<p class="xs muted">{t('evidence.shown_in', { n: shownIn(hits, i) })}</p>{/if}
                <pre class="ex">{h.excerpt}</pre>
                {#if note}<p class="xs">{note.kind === 'exclude' ? t('turns.hit.excluded') : t('turns.hit.corrected', { note: note.note })}</p>{/if}
                {#if h.gone}
                  <p class="xs muted">{t('turns.hit.gone')}</p>
                {:else if h.doc_id && can('memory.review')}
                  <div class="row acts">
                    <Button size="sm" variant="ghost" icon={I.PencilLine} onclick={() => review?.ask(h, 'correct', note?.kind === 'correct' ? note.note : '')}>{t('memory.correct')}</Button>
                    {#if note?.kind !== 'exclude'}<Button size="sm" variant="danger-ghost" icon={I.EyeOff} onclick={() => review?.ask(h, 'exclude')}>{t('memory.exclude')}</Button>{/if}
                  </div>
                {/if}
              </li>
            {/each}
          </ul>
        </div>
      </li>
    {/if}
    <li>
      <span class="dot accent"><I.Bot size={14} aria-hidden="true" /></span>
      <div><h3>{t('turns.step.answer')}</h3>{#if b.error}<p class="err break">{b.error}</p>{:else}<p class="msg">{b.answer || t('lab.silent')}</p>{/if}{#if b.answer_retry}<p class="xs muted">{t('turns.answer_retry')}</p>{/if}{#if b.answer_loop}<p class="xs muted">{t('turns.answer_loop')}</p>{/if}<TurnMark {turn} {onmark} /></div>
    </li>
    {#if llm.length}
      <li>
        <span class="dot"><I.Activity size={14} aria-hidden="true" /></span>
        <div>
          <h3>{t('turns.step.calls', { n: llm.length })}</h3>
          <ul class="calls">
            {#each llm as c}
              <li>
                <div class="row small"><span class="chip">{t(`role.${c.role}`)}</span><span class="mono break">{c.model}</span>{#if c.upstream}<span class="chip mono" title={t('turns.calls.upstream_hint')}>{c.upstream}</span>{/if}{#if c.fallback}<span class="chip warn">{t('turns.calls.fallback')}</span>{/if}<span class="spacer"></span><span class="num">{ms(c.latency_ms)} · {usd(c.cost_usd, 4)}</span></div>
                <div class="row xs muted"><span class="num" title={t('turns.calls.tokens_hint')}>{tokens(c)}</span>{#if c.reasoning_tokens > 0}<span class="num" title={t('turns.calls.thinking_hint')}>{t('turns.calls.thinking', { n: num(c.reasoning_tokens) })}</span>{/if}{#if c.class === 'canceled'}<span class="chip">{t('turns.calls.given_up')}</span>{:else if c.class}<span class="chip err">{cls(c.class)}</span>{:else if c.finish_reason}<span>{c.finish_reason}</span>{/if}</div>
              </li>
            {/each}
          </ul>
        </div>
      </li>
    {/if}
    {#if toolCalls.length}
      <li>
        <span class="dot"><I.Wrench size={14} aria-hidden="true" /></span>
        <div>
          <h3>{t('turns.step.tool_calls', { n: toolCalls.length })}</h3>
          <ul class="calls">
            {#each toolCalls as c}
              <li>
                <div class="row small"><span class="chip">{toolName(c.tool)}</span>{#if c.provider}<span class="chip mono">{c.provider}</span>{/if}<span class="muted">{c.guard === 'skipped' ? t('turns.tool.skipped') : code('turns.tool_status', c.status)}</span>{#if c.class}<span class="chip" class:err={c.class !== 'canceled'}>{cls(c.class)}</span>{/if}<span class="spacer"></span><span class="num">{ms(c.latency_ms)}{c.cost_usd ? ` · ${usd(c.cost_usd, 4)}` : ''}</span></div>
                <div class="row xs muted">
                  {#if c.param_keys?.length}<span>{t('turns.tool.params')}</span>{#each c.param_keys as k}<span class="chip mono">{k}{#if c.param_sources?.[k]} · {t(`turns.tool.source.${c.param_sources[k]}`)}{/if}</span>{/each}{/if}
                  {#if c.result_chars}<span class="num">{t('turns.tool.result', { n: num(c.result_chars) })}</span>{/if}
                </div>
              </li>
            {/each}
          </ul>
        </div>
      </li>
    {/if}
    {#if deliveries.length}
      <li>
        <span class="dot"><I.Send size={14} aria-hidden="true" /></span>
        <div>
          <h3>{t('turns.step.delivery')}</h3>
          <ul class="calls">
            {#each deliveries as d}
              <li>
                <div class="row small"><Status tone={d.sent === d.parts && !d.class ? 'ok' : 'warn'} label={t('turns.delivery.parts', { sent: d.sent, parts: d.parts })} size="sm" />{#if d.retries}<span class="muted">{t('turns.delivery.retries', { n: d.retries })}</span>{/if}{#if d.class}<span class="chip" class:err={d.class !== 'canceled'}>{cls(d.class)}</span>{/if}</div>
                {#if d.reference_dropped}<p class="xs muted">{t('turns.delivery.reference_dropped')}</p>{/if}
              </li>
            {/each}
          </ul>
        </div>
      </li>
    {/if}
  </ol>

  <div class="row">
    <Button href={labHref} size="sm" icon={I.FlaskConical} title={t('turns.rerun_hint')}>{t('turns.rerun')}</Button>
    <Button href="/rooms/{turn.guild_id}/{turn.channel_id}" size="sm" variant="ghost" icon={I.Hash}>{t('turns.room_settings')}</Button>
  </div>
  <JsonView value={turn} />
</article>
<MemoryReview bind:this={review} onsaved={(leaf, kind, note) => (said = { ...said, [leaf]: { kind, note } })} />

<style>
  .td {
    display: flex;
    flex-direction: column;
    gap: var(--s-4);
  }
  header {
    display: flex;
    align-items: center;
    gap: var(--s-2);
    flex-wrap: wrap;
  }
  .tl {
    list-style: none;
    margin: 0;
    padding: 0;
    position: relative;
  }
  .tl::before {
    content: '';
    position: absolute;
    inset-inline-start: 13px;
    top: 14px;
    bottom: 14px;
    width: 2px;
    background: var(--border);
  }
  .tl > li {
    position: relative;
    display: flex;
    gap: var(--s-3);
    padding-bottom: var(--s-4);
    animation: enter 360ms var(--ease) both;
  }
  .tl > li:nth-child(2) { animation-delay: 60ms; }
  .tl > li:nth-child(3) { animation-delay: 120ms; }
  .tl > li:nth-child(4) { animation-delay: 180ms; }
  .tl > li:nth-child(5) { animation-delay: 240ms; }
  .tl > li > div {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }
  .dot {
    position: relative;
    z-index: 1;
    display: grid;
    place-items: center;
    flex: none;
    width: 28px;
    height: 28px;
    border-radius: 999px;
    background: var(--surface-2);
    color: var(--text-muted);
    box-shadow: 0 0 0 3px var(--surface);
  }
  .dot.accent {
    background: var(--accent-soft);
    color: var(--accent-text);
  }
  h3 {
    font-size: var(--text-sm);
    padding-top: 4px;
  }
  .time summary {
    cursor: pointer;
    padding: 4px 0;
  }
  .time[open] summary {
    margin-bottom: 6px;
  }
  .msg {
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }
  .plan,
  .tools,
  .hits {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .calls {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .calls > li {
    padding: 8px 12px;
    border-radius: var(--r-lg);
    background: var(--surface-2);
    display: flex;
    flex-direction: column;
    gap: 4px;
  }
  .calls .row {
    display: flex;
    gap: 6px;
    align-items: center;
    flex-wrap: wrap;
  }
  .chip.auto {
    background: transparent;
    outline: 1px dashed var(--border);
  }
  .chip.err {
    color: var(--danger);
  }
  .chip.warn {
    color: var(--warn);
  }
  .tools li {
    display: flex;
    gap: 8px;
    align-items: center;
    flex-wrap: wrap;
  }
  .hits li {
    padding: 10px 12px;
    border-radius: var(--r-lg);
    background: var(--surface-2);
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .ex {
    margin: 0;
    font-family: var(--font);
    font-size: var(--text-sm);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    max-height: 180px;
    overflow: auto;
  }
  .sum {
    color: var(--text-muted);
  }
  .acts {
    gap: 4px;
  }
  .err {
    color: var(--danger);
  }
</style>
