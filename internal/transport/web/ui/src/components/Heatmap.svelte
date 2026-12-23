<script lang="ts">
  import { t } from '../lib/i18n.svelte'
  import { scrollable } from '../lib/scrollable'
  import Button from './Button.svelte'
  // weekday × hour. A cell shows its value as a shade; the line under the grid spells out the one that is
  // pointed at, tapped or focused, and the table view shows them all.
  let { data, label }: { data: number[][]; label: string } = $props()
  const max = $derived(Math.max(1, ...data.flat()))
  const days = $derived([0, 1, 2, 3, 4, 5, 6].map((d) => t(`weekday.${d}`)))
  const cell = (d: number, h: number, key = 'heatmap.cell') => t(key, { day: days[d], hour: h, n: data[d]?.[h] ?? 0 })
  const summary = $derived.by(() => {
    const all = data.flat()
    const i = all.indexOf(Math.max(0, ...all))
    return all[i] > 0 ? cell(Math.floor(i / 24), i % 24, 'heatmap.busiest') : t('heatmap.none')
  })
  let asTable = $state(false)
  let at = $state<{ d: number; h: number } | null>(null)
  function pick(e: Event) {
    const { d, h } = (e.target as HTMLElement).dataset
    if (d !== undefined && h !== undefined) at = { d: Number(d), h: Number(h) }
  }
  // a finger "leaves" as soon as it is lifted, so only a mouse puts the summary back
  const leave = (e: PointerEvent) => e.pointerType === 'mouse' && (at = null)
</script>

{#if asTable}
  <div use:scrollable class="table-scroll">
    <table class="table values">
      <caption class="sr-only">{label}. {summary}</caption>
      <thead>
        <tr>
          <th scope="col">{t('heatmap.day')}</th>
          {#each Array(24) as _, h}<th scope="col" class="num">{h}</th>{/each}
        </tr>
      </thead>
      <tbody>
        {#each data as row, d}
          <tr>
            <th scope="row">{days[d]}</th>
            {#each row as v}<td class="num">{v}</td>{/each}
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{:else}
  <div use:scrollable class="hm" role="table" aria-label="{label}. {summary}" onpointerover={pick} onpointerdown={pick} onfocusin={pick} onpointerleave={leave}>
    <div class="row head" role="row">
      <span role="columnheader"><span class="sr-only">{t('heatmap.day')}</span></span>
      {#each Array(24) as _, h}<span role="columnheader" class="hh">{#if h % 3 === 0}{h}{:else}<span class="sr-only">{h}</span>{/if}</span>{/each}
    </div>
    {#each data as row, d}
      <div class="row" role="row">
        <span role="rowheader" class="dd">{days[d]}</span>
        {#each row as v, h}
          <span role="cell" tabindex="-1" class="cell" data-d={d} data-h={h} style:--a={v / max} style:--i={d * 24 + h} title={cell(d, h)} aria-label={cell(d, h)}></span>
        {/each}
      </div>
    {/each}
  </div>
{/if}
<div class="foot">
  <p class="readout small muted">{asTable || !at ? summary : cell(at.d, at.h)}</p>
  <Button size="sm" variant="ghost" aria-pressed={asTable} onclick={() => (asTable = !asTable)}>{t('heatmap.as_table')}</Button>
</div>

<style>
  .hm {
    display: flex;
    flex-direction: column;
    gap: 3px;
    font-size: var(--text-xs);
    color: var(--text-subtle);
    overflow-x: auto;
  }
  .row {
    display: grid;
    grid-template-columns: 28px repeat(24, minmax(10px, 1fr));
    gap: 3px;
    align-items: center;
  }
  .foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: var(--s-2);
    margin-top: var(--s-3);
  }
  .readout {
    margin: 0;
  }
  .values th,
  .values td {
    padding: 4px 6px;
    text-align: end;
  }
  .values th[scope='row'],
  .values th:first-child {
    text-align: start;
  }
  /* on a phone 24 columns fit only with narrower gaps */
  @media (max-width: 560px) {
    .row {
      grid-template-columns: 24px repeat(24, minmax(8px, 1fr));
      gap: 2px;
    }
  }
  .hh,
  .dd {
    text-align: center;
  }
  /* a two-digit hour over a 10px column overflows it instead of breaking into two lines */
  .hh {
    white-space: nowrap;
    overflow: visible;
    min-width: 0;
  }
  .cell {
    aspect-ratio: 1;
    border-radius: 3px;
    background: color-mix(in oklab, var(--chart-1) calc(var(--a) * 100%), var(--surface-2));
    animation: pop 400ms var(--ease) both;
    animation-delay: calc(var(--i) * 2ms);
  }
  @keyframes pop {
    from {
      opacity: 0;
      scale: 0.4;
    }
  }
</style>
