<script lang="ts">
  // "Why no answer?": what keeps the bot silent in one room (channels.why), each reason with the place where it is
  // changed. It judges the room; the last line says that it cannot judge one message.
  import { untrack } from 'svelte'
  import { t } from '../lib/i18n.svelte'
  import { call } from '../lib/api.svelte'
  import { latest } from '../lib/seqload'
  import Dialog from './Dialog.svelte'
  import Button from './Button.svelte'
  import Skeleton from './Skeleton.svelte'
  import Status from './Status.svelte'
  import * as I from '../lib/icons'

  type Gate = { key: string; blocks: boolean; args?: Record<string, any>; route: string }
  let { open = $bindable(false), guild, channel }: { open?: boolean; guild: string; channel: string } = $props()
  const uid = $props.id()
  let gates = $state<Gate[] | null>(null)
  let error = $state('')
  const loads = latest()
  async function load(g: string, c: string) {
    const live = loads.start()
    gates = null
    error = ''
    const r = await call('channels.why', { guild_id: g, channel_id: c })
    if (!live()) return
    if (r.ok) gates = r.output.gates
    else error = r.error?.message ?? ''
  }
  $effect(() => {
    const [on, g, c] = [open, guild, channel]
    if (on) untrack(() => void load(g, c))
  })
  const blocking = $derived((gates ?? []).filter((w) => w.blocks))
  const notes = $derived((gates ?? []).filter((w) => !w.blocks))
  const text = (w: Gate) => t(`why.${w.key}`, w.args?.missing ? { missing: w.args.missing.map((p: string) => t(`perm.${p}`)).join(', ') } : { ...w.args })
</script>

{#snippet reasons(list: Gate[])}
  <ul>
    {#each list as w (w.key)}
      <li><span id="{uid}-{w.key}">{text(w)}</span>
        <a href={w.route} aria-describedby="{uid}-{w.key}" onclick={() => (open = false)}>{w.key === 'last_failed' ? t('why.see') : t('why.go')}</a></li>
    {/each}
  </ul>
{/snippet}

<Dialog bind:open title={t('why.title')}>
  <div class="stack" aria-busy={!gates && !error}>
    {#if error}
      <div class="callout danger"><span class="ic"><I.CircleAlert size={16} /></span><span class="break">{error}</span></div>
    {:else if !gates}
      <Skeleton lines={4} />
    {:else}
      <p role="status"><Status tone={blocking.length ? 'danger' : 'ok'} label={t(blocking.length ? 'why.blocked' : 'why.none')} /></p>
      {#if blocking.length}{@render reasons(blocking)}{/if}
      {#if notes.length}
        <h3 class="small">{t('why.notes')}</h3>
        {@render reasons(notes)}
      {/if}
      <p class="xs muted">{t('why.scope')}</p>
    {/if}
  </div>
  {#snippet footer()}
    <Button href="/turns?channel={channel}" icon={I.MessagesSquare} onclick={() => (open = false)}>{t('why.turns')}</Button>
    <Button variant="primary" onclick={() => (open = false)}>{t('common.close')}</Button>
  {/snippet}
</Dialog>

<style>
  p,
  h3 {
    margin: 0;
  }
  ul {
    display: grid;
    gap: var(--s-2);
    margin: 0;
    padding: 0;
    list-style: none;
  }
  li {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: 2px var(--s-4);
    font-size: var(--text-sm);
  }
  li span {
    flex: 1 1 260px;
  }
  a {
    flex-shrink: 0;
  }
</style>
