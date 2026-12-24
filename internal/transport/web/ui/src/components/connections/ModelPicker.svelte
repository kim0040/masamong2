<script lang="ts">
  // picking a role's model from its provider's catalog (or typing one, for a host that lists none);
  // the catalog mode is read-only: role changes stay in the roles table
  import { tick } from 'svelte'
  import { t } from '../../lib/i18n.svelte'
  import { scrollable } from '../../lib/scrollable'
  import { call } from '../../lib/api.svelte'
  import { cfg, patchConfig } from '../../lib/config.svelte'
  import { navigate } from '../../lib/router.svelte'
  import { toast } from '../../lib/toast.svelte'
  import { num, usd, relative } from '../../lib/format'
  import { latest } from '../../lib/seqload'
  import { embedReindexAsk, type EmbedAsk } from '../../lib/embedswitch'
  import { chatRole, filterModels, effortRole, effortOps, effortFits, reasonKey, type ModelSort } from '../../lib/connections'
  import type { Connections } from '../../lib/connections.svelte'
  import Dialog from '../Dialog.svelte'
  import Field from '../Field.svelte'
  import Input from '../Input.svelte'
  import Select from '../Select.svelte'
  import Button from '../Button.svelte'
  import Confirm from '../Confirm.svelte'
  import CapTags from './CapTags.svelte'
  import * as I from '../../lib/icons'

  let { conn }: { conn: Connections } = $props()

  let modelsFor = $state('')
  let modelProv = $state('')
  let modelList = $state<any[]>([])
  let modelFilter = $state('')
  let modelSort = $state<ModelSort>('list')
  let loadingModels = $state(false)
  let listState = $state<'idle' | 'ok' | 'no_list' | 'unconfigured' | 'error' | 'empty_provider'>('idle')
  let listError = $state('')
  let listMeta = $state<any>({})
  // an Anthropic-format host that answers /messages only has no list: the model ID is typed
  let typedModel = $state('')
  const loads = latest()
  const probes = latest()

  // the role's configured provider first, then the first configured provider, then the first one in sorted order
  const roleProvider = (role: string) => {
    const cur = cfg.doc?.models?.[role]?.provider
    const configured = conn.modelProviderIds.filter((id) => conn.provById[id]?.configured)
    if (cur && conn.modelCaps[cur] && conn.provById[cur]?.configured) return cur
    return configured[0] ?? conn.modelProviderIds[0] ?? ''
  }
  function resetView() {
    modelFilter = ''
    modelSort = 'list'
    typedModel = ''
    probeResults = {}
    probeBusy = {}
  }
  export async function browse(role: string, provider = roleProvider(role)) {
    loads.cancel()
    probes.cancel()
    modelsFor = role
    modelProv = provider
    modelList = []
    listMeta = {}
    listError = ''
    listState = provider ? 'idle' : 'empty_provider'
    resetView()
    await loadModels(false)
  }
  async function loadModels(refresh: boolean) {
    if (!modelProv) {
      listState = 'empty_provider'
      modelList = []
      loadingModels = false
      return
    }
    if (refresh) {
      probes.cancel()
      probeBusy = {}
      probeResults = {}
    }
    const live = loads.start()
    loadingModels = true
    listError = ''
    const r = await call('models.list', { provider: modelProv, role: modelsFor === 'embed' ? 'embedding' : modelsFor === 'image' ? 'image' : '', refresh })
    if (!live()) return
    loadingModels = false
    listMeta = r.ok ? (r.output ?? {}) : {}
    modelList = r.ok ? (r.output.models ?? []) : []
    listState = !r.ok ? 'error' : r.output?.status === 'no_list' ? 'no_list' : r.output?.status === 'unconfigured' ? 'unconfigured' : 'ok'
    listError = r.ok ? '' : (r.error?.message ?? t('conn.models_failed'))
  }
  function changeProvider(provider: string) {
    loads.cancel()
    probes.cancel()
    modelProv = provider
    // Rows, prices, errors and probe answers belong to the account that fetched them. Never leave
    // them actionable under the next account while its catalog is still loading.
    modelList = []
    listMeta = {}
    listError = ''
    listState = provider ? 'idle' : 'empty_provider'
    resetView()
    void loadModels(false)
  }

  // an indexed embedding model is only switched after the operator confirms the re-index it implies:
  // the server refuses (with the estimate) until the request carries include_embed
  let embedAsk = $state<(EmbedAsk & { provider: string; model: string }) | null>(null)
  let embedOpen = $state(false)
  // after a chat-style role gets its model, the same dialog asks for the reasoning level of that model
  let done = $state<{ role: string; provider: string; model: string; effort: string; reasoning: { reasoning?: boolean; efforts?: string[] } } | null>(null)
  let effortPick = $state('')
  async function saveEffort() {
    if (!done) return
    const r = await patchConfig(effortOps(done.role, effortPick), { success: t('conn.effort_saved') })
    if (r.ok) closePicker()
  }
  async function closePicker() {
    const role = modelsFor
    loads.cancel()
    probes.cancel()
    modelsFor = ''
    done = null
    await tick()
    if (role !== 'catalog') document.querySelector<HTMLElement>(`[data-change-model="${role}"]`)?.focus()
  }
  async function pickModel(role: string, model: string, includeEmbed = false) {
    if (role === 'catalog') return
    const provider = modelProv
    const before = cfg.doc?.models?.[role]?.effort ?? ''
    const listed = modelList.find((m) => m.id === model)
    const r = await call('models.select', includeEmbed ? { role, provider, model, include_embed: true } : { role, provider, model })
    if (r.ok) {
      toast('ok', t('conn.model_set', { role: t(`role.${role}`), model }), includeEmbed ? t('conn.rec_reindex') : undefined, includeEmbed ? { label: t('conn.rec_reindex_go'), run: () => navigate('/blocks') } : undefined)
      if (effortRole(role)) {
        effortPick = before
        done = { role, provider, model, effort: before, reasoning: listed && (listed.reasoning !== undefined || listed.efforts) ? { reasoning: listed.reasoning, efforts: listed.efforts } : conn.reasoningOf(provider, model) }
        return
      }
      await closePicker()
      return
    }
    const ask = role === 'embed' && !includeEmbed ? embedReindexAsk(r.error) : null
    if (ask) {
      embedAsk = { ...ask, provider, model }
      embedOpen = true
    } else toast('error', r.error?.message ?? '')
  }
  const embedBody = (a: EmbedAsk | null) =>
    !a ? '' : !a.known ? t('conn.embed_change_note') : t('conn.embed_switch_body', { leaves: num(a.leaves), rooms: num(a.rooms) }) + (a.tokens > 0 ? ` ${t('conn.embed_switch_tokens', { tokens: num(a.tokens) })}` : '')
  async function confirmEmbedSwitch() {
    if (!embedAsk) return
    const { provider, model } = embedAsk
    modelProv = provider
    embedOpen = false
    await tick()
    await pickModel('embed', model, true)
  }

  // vision probe: a paid diagnostic of one listed or typed model, never a role change and never raw output
  let probeAsk = $state<{ provider: string; model: string } | null>(null)
  let probeOpen = $state(false)
  let probeBusy = $state<Record<string, boolean>>({})
  let probeResults = $state<Record<string, string>>({})
  let probeAnnounce = $state('')
  const askProbe = (model: string) => {
    if (probePending || probeUnavailable) return
    probeAsk = { provider: modelProv, model }
    probeOpen = true
  }
  async function runProbe() {
    if (!probeAsk) return
    const { provider, model } = probeAsk
    const live = probes.start()
    probeBusy[model] = true
    const r = await call('models.test_vision', { provider, model, confirm_cost: true })
    if (!live()) return
    probeBusy[model] = false
    probeResults[model] = r.ok ? String(r.output?.status ?? 'inconclusive') : 'error'
    probeAnnounce = t('conn.vision_probe_result', { model, status: probeText(probeResults[model]) })
    if (!r.ok) toast('error', t('conn.vision_probe_failed'), r.error?.message)
  }
  const probeText = (status: string) => t(`conn.vision_probe.${status}`)
  const probeOffered = (m: any) => modelsFor === 'vision' || (modelsFor === 'catalog' && (m.kind === 'chat' || m.kind === 'unknown') && m.image_input !== false)
  const probePending = $derived(Object.values(probeBusy).some(Boolean))
  const probeUnavailable = $derived(!modelProv || listState === 'unconfigured' || listState === 'empty_provider' || conn.isPractice(conn.provById[modelProv] ?? {}))

  // a list that says nothing about picture input (name-based lists) cannot narrow the vision role
  const listKnowsImages = $derived(modelList.some((m) => m.image_input !== undefined))
  const imageUnknown = $derived(modelsFor === 'vision' && modelList.length > 0 && !listKnowsImages)
  const filteredModels = $derived(filterModels(modelList, modelsFor, modelFilter, modelSort))
  const perM = (v: number | undefined) => (typeof v === 'number' ? usd(v) : t('conn.price_none'))
  const isCurrent = (m: any) => cfg.doc?.models?.[modelsFor]?.model === m.id && cfg.doc?.models?.[modelsFor]?.provider === modelProv
  const title = $derived(modelsFor === 'catalog' ? t('conn.catalog_title', { provider: conn.provName(modelProv) }) : t('conn.pick_model', { role: t(`role.${modelsFor}`) }))
  const description = $derived(done ? t('conn.effort_step_desc') : modelsFor === 'catalog' ? t('conn.catalog_desc') : t('conn.pick_model_desc'))
  const fetched = $derived(listMeta.fetched_at ? relative(listMeta.fetched_at) : '')
</script>

{#snippet stepFooter()}
  {#if done}
    <Button variant="ghost" onclick={closePicker}>{effortPick === done.effort ? t('common.done') : t('conn.effort_keep')}</Button>
    <Button variant="primary" disabled={effortPick === done.effort} onclick={saveEffort}>{t('conn.effort_save')}</Button>
  {/if}
{/snippet}

<Dialog open={!!modelsFor} footer={done ? stepFooter : undefined} onclose={closePicker} {title} {description} size="lg">
  {#if done}
    {@const step = done}
    <div class="stack">
      <div class="callout"><span class="ic"><I.Check size={16} /></span><span class="small">{t('conn.model_set', { role: t(`role.${step.role}`), model: step.model })}</span></div>
      <Field id="mneffort" label={t('conn.effort')} hint={`${t(step.role === 'summary' ? 'conn.effort_hint_summary' : 'conn.effort_hint')} ${t(`${reasonKey(step.reasoning)}_hint`)}`}>{#snippet children({ id, describedby })}<Select {id} aria-describedby={describedby} bind:value={effortPick} options={conn.effortOptions(step.reasoning, effortPick, step.role)} />{/snippet}</Field>
      {#if !effortFits(step.reasoning, step.effort)}<div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span class="small">{t('conn.effort_unfit', { level: t(`conn.effort.${step.effort}`) })}</span></div>{/if}
    </div>
  {:else}
  <div class="stack">
    <div class="sr-only" aria-live="polite">{probeAnnounce}</div>
    {#if Object.keys(conn.modelCaps).length > 1}
      <Field id="mprov" label={t('conn.model_provider')} hint={t('conn.model_provider_hint')}>{#snippet children({ id, describedby })}<Select {id} aria-describedby={describedby} value={modelProv} onchange={(e) => changeProvider((e.currentTarget as HTMLSelectElement).value)} options={conn.modelProviderIds.map((pid) => ({ value: pid, label: conn.provName(pid) }))} />{/snippet}</Field>
    {:else if modelProv}<p class="small muted">{t('conn.model_provider_one', { name: conn.provName(modelProv) })}</p>{/if}

    <div class="status-row xs" aria-live="polite">
      {#if loadingModels}<span class="muted">{t('common.loading')}</span>
      {:else if listState === 'error'}<span class="errtext">{t('conn.catalog_error')}</span>{#if listError}<span class="muted"> · {listError}</span>{/if}
      {:else if listState === 'unconfigured'}<span class="muted">{t('conn.catalog_unconfigured')}</span>
      {:else if listState === 'no_list'}<span class="muted">{t('conn.no_list_note')}</span>
      {:else if listState === 'empty_provider'}<span class="muted">{t('conn.catalog_no_provider')}</span>
      {:else if listMeta.status === 'ok'}
        <span class="muted">{t(`conn.catalog_source.${listMeta.catalog_source ?? 'provider'}`)}{#if fetched}{' '}· {t('conn.catalog_fetched', { when: fetched })}{/if}{#if listMeta.stale}{' '}· {t('conn.catalog_stale')}{/if}{#if listMeta.cached && !listMeta.stale}{' '}· {t('conn.catalog_cached')}{/if}</span>
      {/if}
      <span class="spacer"></span>
      {#if modelProv}<Button size="sm" variant="ghost" icon={I.RefreshCw} loading={loadingModels} onclick={() => loadModels(true)}>{t('conn.refresh_models')}</Button>{/if}
    </div>
    {#if listMeta.status === 'ok'}<p class="xs muted">{t('conn.catalog_not_inference')}</p>{/if}
    {#if listState === 'error'}<div class="callout warn" role="alert"><span class="ic"><I.TriangleAlert size={16} /></span><span class="small">{t('conn.catalog_error_recovery')}</span></div>{/if}
    {#if imageUnknown}<div class="callout"><span class="ic"><I.Info size={16} /></span><span class="small">{t('conn.vision_unknown_note')}</span></div>{/if}
    {#if chatRole(modelsFor) && modelList.some((m) => m.supports_tools === false)}<div class="callout"><span class="ic"><I.Info size={16} /></span><span class="small">{t('conn.no_tools_note')}</span></div>{/if}
    {#if modelsFor === 'embed'}<div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span class="small">{t('conn.embed_change_note')}</span></div>{/if}
    {#if modelsFor === 'rerank' && conn.modelCaps[modelProv] && !conn.modelCaps[modelProv].rerank}<div class="callout"><span class="ic"><I.Info size={16} /></span><span class="small">{t('conn.rerank_unsupported')}</span></div>{/if}
    <div class="browse-bar">
      <div class="grow"><Input type="search" bind:value={modelFilter} placeholder={t('conn.model_search')} aria-label={t('conn.model_search')} /></div>
      <Select aria-label={t('conn.sort')} bind:value={modelSort} options={[{ value: 'list', label: t('conn.sort_list') }, { value: 'price_asc', label: t('conn.sort_price_asc') }, { value: 'price_desc', label: t('conn.sort_price_desc') }, { value: 'ctx', label: t('conn.sort_ctx') }]} />
    </div>

    {#if modelsFor !== 'catalog'}
      <details class="manual">
        <summary class="small">{t('conn.manual_model')}</summary>
        <div class="browse-bar manual-body">
          <div class="grow"><Field id="typedm" label={t('conn.typed_model')} hint={t('conn.fb_model_hint')}>{#snippet children({ id, describedby })}<Input {id} aria-describedby={describedby} bind:value={typedModel} mono autocomplete="off" />{/snippet}</Field></div>
          <Button variant="primary" disabled={!typedModel.trim()} onclick={() => pickModel(modelsFor, typedModel.trim())}>{t('conn.use')}</Button>
          {#if modelsFor === 'vision'}<Button variant="ghost" icon={I.Eye} aria-label={`${t('conn.vision_test')} ${typedModel.trim()}`} disabled={!typedModel.trim() || probePending || probeUnavailable} onclick={() => askProbe(typedModel.trim())}>{t('conn.vision_test')}</Button>{/if}
        </div>
        {#if probeResults[typedModel.trim()]}<p class="xs" aria-live="polite">{t('conn.vision_probe_result', { model: typedModel.trim(), status: probeText(probeResults[typedModel.trim()]) })}</p>{/if}
      </details>
    {/if}

    {#if loadingModels && !modelList.length}<p class="small muted">{t('common.loading')}</p>
    {:else if !filteredModels.length}<p class="small muted">{modelList.length ? t('conn.no_models_match') : listState === 'ok' ? t('conn.catalog_empty') : listState === 'no_list' ? t(modelsFor === 'catalog' ? 'conn.no_list_catalog_empty' : 'conn.no_list_manual_empty') : t('conn.no_models')}</p>
    {:else}
      <div use:scrollable class="table-scroll models">
        <table class="table">
          <thead><tr><th>{t('conn.model')}</th><th class="r supp">{t('conn.ctx')}</th><th class="r supp">{t('conn.col_in')}</th><th class="r supp">{t('conn.col_out')}</th><th class="r supp">{t('conn.col_cached')}</th><th><span class="sr-only">{t('common.actions')}</span></th></tr></thead>
          <tbody>
            {#each filteredModels as m (m.id)}
              <tr><td><div class="small">{m.name}</div><div class="xs mono subtle wrapid">{m.id}</div><CapTags {m} chat={chatRole(modelsFor)} vision={modelsFor === 'vision'} catalog={modelsFor === 'catalog'} probe={probeResults[m.id]} />
                  <dl class="mobile-meta xs muted">
                    <div><dt>{t('conn.ctx')}</dt><dd>{m.context_length ? num(m.context_length) : '–'}</dd></div>
                    <div><dt>{t('conn.col_in')}</dt><dd>{perM(m.in_per_mtok)}</dd></div>
                    <div><dt>{t('conn.col_out')}</dt><dd>{m.in_per_mtok === undefined ? '–' : perM(m.out_per_mtok)}</dd></div>
                    <div><dt>{t('conn.col_cached')}</dt><dd>{m.cached_per_mtok === undefined ? '–' : perM(m.cached_per_mtok)}</dd></div>
                  </dl></td>
                <td class="r num xs supp">{m.context_length ? num(m.context_length) : '–'}</td>
                <td class="r num xs supp" class:muted={m.in_per_mtok === undefined}>{perM(m.in_per_mtok)}</td>
                <td class="r num xs supp">{m.in_per_mtok === undefined ? '–' : perM(m.out_per_mtok)}</td>
                <td class="r num xs supp">{m.cached_per_mtok === undefined ? '–' : perM(m.cached_per_mtok)}</td>
                <td class="r actions"><div class="row end">
                  {#if modelsFor !== 'catalog'}<Button size="sm" variant={isCurrent(m) ? 'secondary' : 'ghost'} aria-label={`${isCurrent(m) ? t('conn.current') : t('conn.use')} ${m.id}`} disabled={isCurrent(m)} onclick={() => pickModel(modelsFor, m.id)}>{isCurrent(m) ? t('conn.current') : t('conn.use')}</Button>{/if}
                  {#if probeOffered(m)}<Button size="sm" variant="ghost" icon={I.Eye} aria-label={`${t('conn.vision_test')} ${m.id}`} loading={probeBusy[m.id]} disabled={probePending || probeUnavailable} onclick={() => askProbe(m.id)}>{t('conn.vision_test')}</Button>{/if}
                </div>{#if probeResults[m.id]}<div class="xs muted probe-result">{probeText(probeResults[m.id])}</div>{/if}</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </div>
  {/if}
</Dialog>

<Confirm bind:open={embedOpen} title={t('conn.embed_switch_title')} body={embedBody(embedAsk)} confirmLabel={t('conn.embed_switch_confirm')} onconfirm={confirmEmbedSwitch} />
<Confirm bind:open={probeOpen} title={t('conn.vision_probe_title')} body={probeAsk ? t('conn.vision_probe_body', { provider: conn.provName(probeAsk.provider), model: probeAsk.model }) : ''} confirmLabel={t('conn.vision_probe_confirm')} onconfirm={runProbe} />

<style>
  .grow {
    flex: 1 1 240px;
    min-width: 0;
  }
  .models {
    max-height: 56vh;
  }
  .browse-bar {
    display: flex;
    flex-wrap: wrap;
    gap: var(--s-2);
    align-items: center;
  }
  .browse-bar > :global(.wrap) {
    flex: 0 1 200px;
  }
  .status-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px var(--s-2);
    min-height: 28px;
  }
  .errtext {
    color: var(--danger);
  }
  .manual {
    border-radius: var(--r);
    background: var(--surface-2);
    padding: var(--s-2) var(--s-3);
  }
  .manual summary {
    cursor: pointer;
    font-weight: 600;
  }
  .manual-body {
    margin-top: var(--s-2);
  }
  .wrapid {
    overflow-wrap: anywhere;
  }
  .end {
    justify-content: end;
    flex-wrap: wrap;
  }
  .probe-result {
    text-align: right;
    margin-top: 2px;
  }
  .mobile-meta {
    display: none;
    margin: 4px 0 0;
  }
  @media (max-width: 420px) {
    .mobile-meta {
      display: grid;
      grid-template-columns: minmax(0, 1fr);
      gap: 2px var(--s-3);
    }
    .mobile-meta div {
      display: flex;
      flex-wrap: wrap;
      gap: 4px;
      min-width: 0;
    }
    .mobile-meta dt {
      font-weight: 600;
    }
    .mobile-meta dd {
      margin: 0;
      overflow-wrap: normal;
      white-space: nowrap;
    }
    .supp {
      display: none;
    }
    .actions {
      width: 42%;
    }
    .actions :global(.btn) {
      white-space: normal;
      line-height: 1.2;
    }
    .browse-bar > * {
      flex: 1 1 100%;
    }
    .browse-bar > :global(.wrap) {
      flex: 1 1 100%;
    }
  }
</style>
