<script lang="ts">
  import { t } from '../lib/i18n.svelte'
  import { resource } from '../lib/resource.svelte'
  import { num, ms, pct } from '../lib/format'
  import { turnsHref, viewKey } from '../lib/turnlist'
  import { scrollable } from '../lib/scrollable'
  import Card from './Card.svelte'
  import Button from './Button.svelte'
  import Skeleton from './Skeleton.svelte'
  import LoadState from './LoadState.svelte'
  import * as I from '../lib/icons'

  // stats.quality: how long people waited and what they and the operator said about the answers, beside the same number
  // of days before. Each number of the last days leads to its conversations.
  let { days }: { days: string } = $props()
  type Spread = { n: number; p50_ms: number; p90_ms: number }
  type Half = { from: string; to: string; answers: number; errors: number; first?: Spread; whole?: Spread; rated: Record<string, number>; marks: Record<string, number>; signals: Record<string, number>; kinds: Record<string, number> }
  type Row = { label: string; now?: number; before?: number; href?: string; time?: boolean; whole?: boolean }
  const q = resource<any>('stats.quality', () => ({ days: Number(days) }), { live: ['turn'] })
  // only the days that are asked for: the numbers of others would lead to lists that count differently
  const now = $derived((q.data?.days === Number(days) ? q.data.now : undefined) as Half | undefined)
  const before = $derived(q.data?.before as Half | undefined)
  const groups = $derived.by((): { title: string; note?: string; rows: Row[] }[] => {
    if (!now || !before) return []
    const counts = (of: 'rated' | 'marks' | 'signals' | 'kinds', names: string[]): Row[] => names.map((n) => ({ label: t(viewKey(n)), now: now[of][n], before: before[of][n], href: turnsHref(n, days) }))
    const time = (of: 'first' | 'whole', at: 'p50_ms' | 'p90_ms'): Row => ({ label: t(`stats.q.${of}_${at === 'p50_ms' ? 'usual' : 'slow'}`), now: now[of]?.[at], before: before[of]?.[at], time: true })
    return [
      { title: t('stats.q.answers'), rows: [{ label: t('stats.q.answered'), now: now.answers, before: before.answers, whole: true }, { label: t('stats.q.errors'), now: now.errors, before: before.errors, whole: true, href: `/turns?outcome=error&days=${days}` }] },
      { title: t('stats.q.time'), rows: [time('first', 'p50_ms'), time('first', 'p90_ms'), time('whole', 'p50_ms'), time('whole', 'p90_ms')] },
      { title: t('stats.q.people'), rows: [...counts('rated', ['bad', 'good']), ...counts('signals', ['correction', 'retag', 'recall', 'thanks'])] },
      { title: t('stats.q.operator'), rows: counts('marks', ['right', 'wrong', 'stale']) },
      { title: t('stats.q.basis'), rows: counts('kinds', ['search', 'memory', 'unchecked']) },
    ]
  })
  const cell = (r: Row, v: number | undefined) => (v === undefined ? t('stats.q.unknown') : r.time ? ms(v) : num(v))
  const share = (r: Row, v: number | undefined, half: Half | undefined) => (r.time || r.whole || !v || !half?.answers ? '' : pct(v / half.answers, 1))
</script>

<Card padded={false} title={t('stats.quality_title')} description={t('stats.quality_desc')} class="quality">
  {#snippet actions()}<Button size="sm" variant="ghost" href="/lab" icon={I.FlaskConical}>{t('stats.to_lab')}</Button>{/snippet}
  {#if !now || !before}
    <div class="text"><LoadState res={q}><Skeleton lines={8} /></LoadState></div>
  {:else}
    <div use:scrollable class="table-scroll">
      <table class="table">
        <thead><tr><th><span class="sr-only">{t('stats.q.what')}</span></th><th class="r">{t('stats.q.now', { n: q.data.days })}</th><th class="r">{t('stats.q.before', { n: q.data.days })}</th></tr></thead>
        {#each groups as g (g.title)}
          <tbody>
            <tr class="head"><th scope="rowgroup" colspan="3">{g.title}</th></tr>
            {#each g.rows as r (r.label)}
              <tr>
                <td>{r.label}</td>
                <td class="r num">{#if r.href && r.now}<a href={r.href}>{cell(r, r.now)}</a>{:else}{cell(r, r.now)}{/if}{#if share(r, r.now, now)}<span class="xs muted">&nbsp;· {share(r, r.now, now)}</span>{/if}</td>
                <td class="r num muted">{cell(r, r.before)}{#if share(r, r.before, before)}<span class="xs">&nbsp;· {share(r, r.before, before)}</span>{/if}</td>
              </tr>
            {/each}
          </tbody>
        {/each}
      </table>
    </div>
    <p class="xs muted text">{t('stats.q.note')}</p>
  {/if}
</Card>

<style>
  /* the numbers stay near their names */
  :global(.quality) {
    max-width: 820px;
  }
  .text {
    padding: var(--s-3) var(--pad-card);
  }
  .head th {
    position: static;
    padding-top: var(--s-3);
    color: var(--text);
  }
</style>
