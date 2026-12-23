<script lang="ts">
  // Where a reply's time went: one row per step, its bar where the step ran. A table for screen readers.
  import { t, has, toolName } from '../lib/i18n.svelte'
  import { ms } from '../lib/format'
  import { timingLabel, type Timing } from '../lib/timing'
  let { time }: { time: Timing } = $props()
  const at = (v: number) => `${(100 * v) / time.total}%`
  const label = (name: string) => timingLabel(name, t, has, toolName)
</script>

<table class:marked={time.placed && time.first > 0} style:--first={at(time.first)}>
  <thead class="sr-only"><tr><th scope="col">{t('timing.col.step')}</th><th scope="col">{t('timing.col.start')}</th><th scope="col">{t('timing.col.took')}</th></tr></thead>
  <tbody>
    {#each time.bars as b}
      <tr>
        <th scope="row">{label(b.name)}</th>
        <td class="track"><span class="bar" class:waiting={b.waiting} style:inset-inline-start={at(b.start)} style:width={at(b.end - b.start)}></span>{#if time.placed}<span class="sr-only">{ms(b.start)}</span>{/if}</td>
        <td class="num">{ms(b.end - b.start)}</td>
      </tr>
    {/each}
  </tbody>
</table>
{#if time.placed}<p class="xs muted">{t('timing.overlap')}{#if time.first > 0}{' '}{t('timing.line')}{/if}</p>{/if}

<style>
  table {
    width: 100%;
    table-layout: fixed;
    border-collapse: collapse;
    font-size: var(--text-xs);
  }
  tbody th {
    width: 38%;
    padding: 3px 8px 3px 0;
    font-weight: 400;
    text-align: start;
    color: var(--text-muted);
    overflow-wrap: anywhere;
  }
  .num {
    width: 60px;
    text-align: end;
    white-space: nowrap;
  }
  .track {
    position: relative;
    height: 22px;
  }
  .track::before {
    content: '';
    position: absolute;
    inset: 50% 0 auto;
    border-top: 1px solid var(--border);
  }
  .bar {
    position: absolute;
    top: calc(50% - 4px);
    height: 8px;
    min-width: 2px;
    border-radius: 2px;
    background: var(--chart-2);
  }
  /* time in which nothing was done for this reply */
  .bar.waiting {
    background: var(--text-subtle);
  }
  /* when the first message could be read */
  .marked .track::after {
    content: '';
    position: absolute;
    top: 0;
    bottom: 0;
    inset-inline-start: var(--first);
    border-inline-start: 2px solid var(--accent-text);
  }
  p {
    margin-top: 6px;
  }
</style>
