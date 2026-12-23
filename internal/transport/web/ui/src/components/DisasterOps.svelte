<script lang="ts">
  import { t, has } from '../lib/i18n.svelte'
  import { resource } from '../lib/resource.svelte'
  import { patchConfig } from '../lib/config.svelte'
  import { relative, datetime } from '../lib/format'
  import { checksNow, checkNames, lastFailure } from '../lib/disasterchecks'
  import Card from './Card.svelte'
  import Button from './Button.svelte'
  import Status from './Status.svelte'
  import Switch from './Switch.svelte'
  import Field from './Field.svelte'
  import Input from './Input.svelte'
  import KeyValue from './KeyValue.svelte'
  import Skeleton from './Skeleton.svelte'
  import LoadState from './LoadState.svelte'
  import Confirm from './Confirm.svelte'
  import * as I from '../lib/icons'

  // Earthquakes and weather warnings the bot announces on its own (disaster_alerts): the switches,
  // what is announced, and whether its checks reach KMA. A room turns them off on its own page.
  const st = resource<any>('disasters.alerts', () => ({}), { live: ['config'], poll: 60_000 })
  let minDom = $state('')
  let minOver = $state('')
  let busy = $state(false)
  let seen = ''
  $effect(() => {
    const d = st.data
    if (!d) return
    const k = JSON.stringify([d.earthquake_min_domestic, d.earthquake_min_overseas])
    if (k === seen) return
    seen = k
    minDom = String(d.earthquake_min_domestic)
    minOver = String(d.earthquake_min_overseas)
  })
  async function set(path: string[], value: unknown) {
    busy = true
    await patchConfig([{ path: ['disaster_alerts', ...path], value }], { success: t('disaster.saved') })
    busy = false
    void st.refresh()
  }
  async function saveDetails() {
    const dom = Number(minDom)
    const over = Number(minOver)
    if (!(dom > 0 && dom <= 10 && over > 0 && over <= 10)) return
    busy = true
    await patchConfig(
      [
        { path: ['disaster_alerts', 'earthquake_min_domestic'], value: dom },
        { path: ['disaster_alerts', 'earthquake_min_overseas'], value: over },
      ],
      { success: t('disaster.saved') },
    )
    busy = false
    void st.refresh()
  }
  // the switches write the stored disaster_alerts settings (configured); enabled is the effective
  // state, which also needs features.disasters. Configured-on with the feature off shows why.
  let featureOpen = $state(false)
  async function turnFeatureOn() {
    await patchConfig([{ path: ['features', 'disasters'], value: true }], { success: t('disaster.feature_on') })
    void st.refresh()
  }
  const checks = $derived(st.data ? checksNow(st.data) : undefined)
  const failure = $derived(st.data ? lastFailure(st.data) : undefined)
  const why = (c: { error_class?: string; last_error?: string }) => (c.error_class !== 'unknown' && has(`turns.class.${c.error_class}`) ? t(`turns.class.${c.error_class}`) : c.last_error)
  const status = $derived.by(() => {
    const d = st.data
    if (!d) return { tone: 'neutral', label: '' }
    if (!d.configured) return { tone: 'neutral', label: t('disaster.state.off') }
    if (!d.enabled) return { tone: 'warn', label: t(`disaster.waiting.${d.waiting || 'off'}`) }
    if (d.waiting) return { tone: 'warn', label: t(`disaster.waiting.${d.waiting}`) }
    if (checks?.state === 'failing') return { tone: 'danger', label: t('disaster.state.failing') }
    if (checks?.state === 'never') return { tone: 'info', label: t('disaster.state.never') }
    return { tone: 'ok', label: t('disaster.state.on', { n: d.channels }) }
  })
</script>

<Card title={t('disaster.title')} description={t('disaster.desc')}>
  {#if !st.data}<LoadState res={st}><Skeleton lines={5} /></LoadState>
  {:else}
    {@const d = st.data}
    <div class="stack">
      <div class="row"><Status tone={status.tone as any} label={status.label} /></div>
      {#if checks?.state === 'failing'}
        <div class="callout danger"><span class="ic"><I.CircleAlert size={16} aria-hidden="true" /></span><span>{t('attention.disaster_checks_failing', { check: t(`attention.check.${checks.check}`), since: datetime(checks.since) })}</span><Button size="sm" variant="ghost" href="/connections">{t('setup.model.open_connections')}</Button></div>
      {/if}
      <Switch checked={d.configured} disabled={busy} onchange={(v) => set(['enabled'], v)} label={t('disaster.enabled')} hint={t('disaster.enabled_hint')} />
      <Switch checked={d.warnings} disabled={busy || !d.configured} onchange={(v) => set(['warnings'], v)} label={t('disaster.warnings')} hint={t('disaster.warnings_hint')} />
      <Switch checked={d.marine} disabled={busy || !d.configured || !d.warnings} onchange={(v) => set(['marine'], v)} label={t('disaster.marine')} hint={t('disaster.marine_hint')} />
      {#if d.configured && !d.enabled && d.waiting === 'feature_off'}
        <div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('disaster.feature_off')}</span><Button size="sm" variant="primary" onclick={() => (featureOpen = true)}>{t('disaster.feature_turn_on')}</Button></div>
      {/if}
      {#if (d.warning_regions ?? []).length}
        <div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('disaster.legacy_regions', { regions: d.warning_regions.join(', ') })}</span><Button size="sm" variant="ghost" disabled={busy} onclick={() => patchConfig([{ path: ['disaster_alerts', 'warning_regions'], op: 'unset' }], { success: t('disaster.saved') })}>{t('disaster.legacy_regions_clear')}</Button></div>
      {/if}
      <div class="callout"><span class="ic"><I.Info size={16} /></span><span>{t('disaster.rooms_hint')}</span><Button size="sm" variant="ghost" href="/rooms" icon={I.ArrowRight}>{t('disaster.rooms_link')}</Button></div>
      <div class="form-grid">
        <Field id="dmin" label={t('disaster.min_domestic')}>{#snippet children({ id })}<Input {id} bind:value={minDom} type="number" min="1" max="10" step="0.1" inputmode="decimal" />{/snippet}</Field>
        <Field id="omin" label={t('disaster.min_overseas')}>{#snippet children({ id })}<Input {id} bind:value={minOver} type="number" min="1" max="10" step="0.1" inputmode="decimal" />{/snippet}</Field>
      </div>
      <div class="row"><Button size="sm" icon={I.Save} loading={busy} onclick={saveDetails}>{t('common.save')}</Button></div>
      <KeyValue items={[
        ...checkNames(d).map((c) => ({ k: t(`disaster.last_ok.${c}`), v: d.state[c].last_ok_at ? relative(d.state[c].last_ok_at) : t('disaster.never') })),
        { k: t('disaster.last_sent'), v: d.state?.last_sent_at ? `${relative(d.state.last_sent_at)} · ${t(`disaster.kind.${d.state.last_sent_kind}`)} · ${t('disaster.sent_channels', { n: d.state.last_sent_channels ?? 0 })}` : t('disaster.never') },
        ...(failure ? [{ k: t('disaster.last_error'), v: `${relative(failure.last_error_at)} · ${why(failure)}` }] : []),
      ]} />
    </div>
  {/if}
</Card>

<Confirm bind:open={featureOpen} title={t('disaster.feature_confirm_title')} body={t('disaster.feature_confirm_body')} confirmLabel={t('disaster.feature_turn_on')} onconfirm={turnFeatureOn} />

<style>
  /* on a phone a button beside the text would leave the text a narrow column */
  .callout {
    flex-wrap: wrap;
  }
  .callout > span:not(.ic) {
    flex: 1 1 220px;
  }
</style>
