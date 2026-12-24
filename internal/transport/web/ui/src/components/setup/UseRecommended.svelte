<script lang="ts">
  // A key of another company: the bot's roles take that company's recommended models, after one look at what changes.
  // Nothing moves without the second press. (Connections has the full dialog, with prices and single roles.)
  import { t } from '../../lib/i18n.svelte'
  import { call } from '../../lib/api.svelte'
  import { focusAfter } from '../../lib/focus'
  import Button from '../Button.svelte'
  import * as I from '../../lib/icons'

  type Pick = { role: string; model: string; changed: boolean }
  let { provider, name, embedReady, onapplied }: { provider: string; name: string; /** the embedding role has a service with a key */ embedReady: boolean; onapplied: () => void | Promise<void> } = $props()
  let picks = $state<Pick[] | null>(null)
  let indexed = $state(false) // memory is stored with today's embedding model: a new one would empty the search
  let busy = $state(false)
  let error = $state('')
  const kept = $derived(indexed && !!picks?.some((p) => p.role === 'embed' && p.changed))
  const changes = $derived((picks ?? []).filter((p) => p.changed && !(p.role === 'embed' && indexed)))
  const noEmbed = $derived(!!picks && !embedReady && !picks.some((p) => p.role === 'embed'))
  async function look() {
    const pressed = document.activeElement
    busy = true
    error = ''
    const r = await call('models.recommend', { provider })
    busy = false
    if (!r.ok) return void (error = r.error?.message ?? t('common.failed'))
    picks = r.output.picks ?? []
    indexed = !!r.output.embed_indexed
    void focusAfter(pressed, 'rec-picks')
  }
  async function apply() {
    busy = true
    error = ''
    const r = await call('models.recommend', { provider, apply: true, picks: Object.fromEntries(changes.map((p) => [p.role, p.model])) })
    if (r.ok) await onapplied()
    else error = r.error?.message ?? t('common.failed')
    busy = false
  }
</script>

<div class="callout warn">
  <span class="ic"><I.Info size={16} /></span>
  <div class="body">
    <p>{t('setup.rec.body')}</p>
    {#if picks && changes.length}
      <dl id="rec-picks" tabindex="-1">
        {#each changes as p (p.role)}<div><dt>{t(`role.${p.role}`)}</dt><dd class="mono break">{p.model}</dd></div>{/each}
      </dl>
      {#if kept}<p class="xs muted">{t('setup.rec.embed_kept')}</p>{/if}
      {#if noEmbed}<p class="xs muted">{t('setup.rec.no_embed')}</p>{/if}
    {:else if picks}<p id="rec-picks" tabindex="-1">{t('setup.rec.none')}</p>{/if}
    {#if error}<p class="err" role="alert">{error}</p>{/if}
    <div class="row wrap">
      {#if !picks}<Button size="sm" variant="primary" loading={busy} onclick={look}>{t('setup.rec.look', { name })}</Button>
      {:else if changes.length}<Button size="sm" variant="primary" loading={busy} onclick={apply}>{t('setup.rec.apply')}</Button>{/if}
      <Button size="sm" variant="ghost" href="/connections">{t('setup.model.open_connections')}</Button>
    </div>
  </div>
</div>

<style>
  .body {
    display: grid;
    gap: var(--s-3);
    min-width: 0;
    flex: 1;
  }
  p,
  dl,
  dd {
    margin: 0;
  }
  dl {
    display: grid;
    gap: var(--s-1);
  }
  dl > div {
    display: flex;
    flex-wrap: wrap;
    gap: 2px var(--s-3);
  }
  dt {
    flex: 0 0 9em;
    font-weight: 550;
  }
  .err {
    color: var(--danger);
    font-weight: 550;
  }
</style>
