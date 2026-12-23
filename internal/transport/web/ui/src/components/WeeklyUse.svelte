<script lang="ts">
  import { t } from '../lib/i18n.svelte'
  import { resource } from '../lib/resource.svelte'
  import { num, shortDate } from '../lib/format'
  import { scrollable } from '../lib/scrollable'
  import Card from './Card.svelte'
  import Skeleton from './Skeleton.svelte'
  import LoadState from './LoadState.svelte'

  // stats.weekly: how much the members use the bot, week by week, in all rooms or in one. Counts only, never who.
  // lengthHref leads to where the length of the replies is set.
  let { guild = '', channel = '', lengthHref, class: cls = '' }: { guild?: string; channel?: string; lengthHref: string; class?: string } = $props()
  type Week = { from: string; calls: number; callers: number; messages: number; calls_per_100?: number; answer_chars?: number; partial?: boolean }
  const use = resource<any>('stats.weekly', () => ({ guild_id: guild, channel_id: channel }), { live: ['turn'] })
  const weeks = $derived([...((use.data?.weeks ?? []) as Week[])].reverse())
  const most = $derived(Math.max(1, ...weeks.map((w) => w.calls)))
  const days = (w: Week) => {
    const end = new Date(w.from + 'T00:00:00')
    end.setDate(end.getDate() + 6)
    return `${shortDate(w.from)} – ${shortDate([end.getFullYear(), end.getMonth() + 1, end.getDate()].map((n) => String(n).padStart(2, '0')).join('-'))}`
  }
</script>

<Card padded={false} title={t('stats.week.title')} description={t('stats.week.desc')} class={cls}>
  {#if !use.data}
    <div class="text"><LoadState res={use}><Skeleton lines={5} /></LoadState></div>
  {:else if !weeks.length}
    <p class="small muted text">{t('stats.week.empty')}</p>
  {:else}
    {#if use.data.regulars}<p class="small text">{t(use.data.stopped ? 'stats.week.stopped' : 'stats.week.stopped_none', { regulars: num(use.data.regulars), stopped: num(use.data.stopped ?? 0), days: use.data.quiet_days })}</p>{/if}
    <div use:scrollable class="table-scroll">
      <table class="table folds">
        <thead><tr><th>{t('stats.week.week')}</th><th>{t('stats.week.calls')}</th><th class="r">{t('stats.week.callers')}</th><th class="r">{t('stats.week.messages')}</th><th class="r">{t('stats.week.per100')}</th><th class="r">{t('stats.week.chars')}</th></tr></thead>
        <tbody>
          {#each weeks as w, i (w.from)}
            <tr>
              <td class="lead nowrap"><span class="num">{days(w)}</span>{#if w.partial}<span class="xs muted">&nbsp;· {t(i === 0 ? 'stats.week.running' : 'stats.week.partial')}</span>{/if}</td>
              <td class="calls" data-l={t('stats.week.calls')}><div class="bar"><span class="num">{num(w.calls)}</span><span class="track"><i class:part={w.partial} style:width="{(100 * w.calls) / most}%"></i></span></div></td>
              <td class="r num" data-l={t('stats.week.callers')}>{num(w.callers)}</td>
              <td class="r num" data-l={t('stats.week.messages')}>{num(w.messages)}</td>
              <td class="r num" data-l={t('stats.week.per100')}>{num(w.calls_per_100, 1)}</td>
              <td class="r num" data-l={t('stats.week.chars')}>{w.answer_chars ? num(w.answer_chars) : '–'}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    <p class="xs muted text">{t('stats.week.length')} <a href={lengthHref}>{t(channel ? 'stats.week.length_here' : 'stats.week.length_rooms')}</a></p>
  {/if}
</Card>

<style>
  .text {
    padding: var(--s-3) var(--pad-card);
  }
  .calls {
    width: 34%;
    min-width: 130px;
  }
  .bar {
    display: flex;
    flex: 1;
    align-items: center;
    gap: var(--s-2);
  }
  .bar .num {
    min-width: 3ch;
    text-align: end;
  }
  .track {
    flex: 1;
  }
  .track i {
    display: block;
    height: 8px;
    border-radius: 2px;
    background: var(--chart-1);
  }
  .track i.part {
    opacity: 0.45;
  }
  @media (max-width: 640px) {
    .calls {
      display: flex;
      flex: 1 1 100%;
      align-items: center;
      gap: var(--s-1);
      width: auto;
    }
    .bar .num {
      min-width: 0;
    }
  }
</style>
