<script lang="ts">
  import { t, has } from '../lib/i18n.svelte'
  import { resource } from '../lib/resource.svelte'
  import { usd, num, ms, pct } from '../lib/format'
  import { modelRows } from '../lib/modeluse'
  import { scrollable } from '../lib/scrollable'
  import Card from './Card.svelte'
  import Button from './Button.svelte'
  import Skeleton from './Skeleton.svelte'
  import LoadState from './LoadState.svelte'

  // usage.models: what each model cost in each of its jobs, and how it did, over the period the page shows.
  let { period }: { period: string } = $props()
  const use = resource<any>('usage.models', () => ({ period }), { live: ['turn'] })
  const rows = $derived(use.data?.period === period ? modelRows(use.data.models ?? [], use.data.cut ?? {}) : null)
  const job = (role: string) => (has(`role.${role}`) ? t(`role.${role}`) : role)
</script>

<Card padded={false} title={t('usage.models')} description={t('usage.models_desc')} class="models">
  {#snippet actions()}<Button size="sm" variant="ghost" href="/connections">{t('usage.m.change')}</Button>{/snippet}
  {#if !rows}
    <div class="wait"><LoadState res={use}><Skeleton lines={5} /></LoadState></div>
  {:else if !rows.length}
    <p class="small muted wait">{t('usage.m.empty')}</p>
  {:else}
    <div use:scrollable class="table-scroll">
      <table class="table folds">
        <thead><tr><th>{t('usage.m.job')}</th><th class="r">{t('usage.m.cost')}</th><th class="r">{t('usage.m.calls')}</th><th class="r" title={t('usage.m.cached_hint')}>{t('usage.m.cached')}</th><th class="r">{t('usage.m.time')}</th><th>{t('usage.m.trouble')}</th></tr></thead>
        <tbody>
          {#each rows as r (r.role + ' ' + r.model)}
            <tr>
              <td class="lead"><strong>{job(r.role)}</strong><div class="xs muted mono break">{r.model || '–'}</div></td>
              <td class="r num side"><strong>{usd(r.cost_usd)}</strong>{#if r.share !== null}<span class="xs muted">&nbsp;· {pct(r.share)}</span>{/if}</td>
              <td class="r num" data-l={t('usage.m.calls')}>{num(r.calls)}</td>
              <td class="r num" data-l={t('usage.m.cached')}>{r.cached === null ? '–' : pct(r.cached)}</td>
              <td class="r num nowrap" data-l={t('usage.m.time_short')}>{#if r.p50_ms}{t('usage.m.about', { usual: ms(r.p50_ms), slow: ms(r.p90_ms) })}{:else}–{/if}</td>
              <td class="trouble" class:none={!r.failed && !r.cut && !r.fallback}>
                {#if r.failed}<span class="bad">{t('usage.m.failed', { n: num(r.failed) })}</span>{/if}
                {#if r.cut}<span class="warn">{t(r.cutOfJob ? 'usage.m.cut_job' : 'usage.m.cut', { n: num(r.cut) })}</span>{/if}
                {#if r.fallback}<span>{t('usage.m.fallback', { n: num(r.fallback) })}</span>{/if}
                {#if !r.failed && !r.cut && !r.fallback}<span class="muted">{t('usage.m.none')}</span>{/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    <p class="xs muted foot">{t('usage.m.note')}{#if use.data.since > use.data.from}&nbsp;{t('usage.m.since', { day: use.data.since })}{/if}</p>
  {/if}
</Card>

<style>
  .wait {
    padding: var(--s-3) var(--pad-card) var(--pad-card);
  }
  .foot {
    padding: var(--s-3) var(--pad-card);
  }
  .trouble span {
    display: block;
  }
  .bad {
    color: var(--danger);
  }
  .warn {
    color: var(--warn);
  }
  :global(.models) {
    margin-bottom: var(--s-4);
  }
  @media (max-width: 640px) {
    .trouble {
      flex-basis: 100%;
    }
    .none {
      display: none;
    }
  }
</style>
