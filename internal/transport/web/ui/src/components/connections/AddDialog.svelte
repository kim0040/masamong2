<script lang="ts">
  // adding a provider: a listed model host, a web service, or any OpenAI-compatible address
  import { t, has } from '../../lib/i18n.svelte'
  import { call } from '../../lib/api.svelte'
  import { toast } from '../../lib/toast.svelte'
  import type { Connections } from '../../lib/connections.svelte'
  import Dialog from '../Dialog.svelte'
  import Field from '../Field.svelte'
  import Input from '../Input.svelte'
  import Select from '../Select.svelte'
  import Button from '../Button.svelte'
  import * as I from '../../lib/icons'

  /** `needskey` runs when the new service needs a key (a keyless one only says it was added). */
  let { conn, needskey }: { conn: Connections; needskey: (id: string) => void } = $props()

  let addOpen = $state(false)
  let addSel = $state('')
  let addId = $state('')
  let addURL = $state('')
  // the request format of a custom address: OpenAI chat completions, or Anthropic's Messages API
  let addAPI = $state('compatible')
  let addErr = $state('')
  let addBusy = $state(false)
  // A model host may have several accounts; only an already-added web service kind is single-instance.
  const present = (sel: string) => {
    const [kind, v] = sel.split(':')
    return kind === 'kind' && (conn.providers.data?.providers ?? []).some((p: any) => !p.builtin && p.kind === v)
  }
  const hostAccounts = (hostID: string): any[] => (conn.providers.data?.providers ?? []).filter((p: any) => conn.modelCaps[p.id]?.host === hostID)
  const defaultExists = (hostID: string): boolean => !!(conn.providers.data?.providers ?? []).some((p: any) => p.id === hostID)
  const customAPIs = $derived.by(() => {
    const apis = [...new Set(((conn.providers.data?.hosts ?? []) as any[]).map((h) => h.api).filter(Boolean))]
    if (!apis.includes('compatible')) apis.push('compatible')
    return apis.map((api) => ({ value: api, label: t(`conn.api.${api}`) }))
  })
  const accountIDValid = (id: string) => /^[a-z][a-z0-9_-]{1,31}$/.test(id)
  export function openAdd() {
    addSel = ''
    addId = ''
    addURL = ''
    addAPI = 'compatible'
    addErr = ''
    addOpen = true
  }
  async function addProvider() {
    addErr = ''
    const [kind, v] = addSel.split(':')
    let input: Record<string, unknown>
    if (kind === 'host') {
      const account = addId.trim()
      if (account && (!accountIDValid(account) || conn.provById[account])) return void (addErr = t('conn.account_id_invalid'))
      if (!account && defaultExists(v)) return void (addErr = t('conn.account_id_required', { example: `${v}-backup` }))
      input = account ? { host: v, id: account } : { host: v }
    } else if (kind === 'kind') input = { kind: v }
    else {
      if (!addId.trim() || !/^https:\/\//.test(addURL.trim())) return void (addErr = t('conn.add_custom_invalid'))
      input = { api: addAPI, id: addId.trim(), base_url: addURL.trim() }
    }
    addBusy = true
    const r = await call('providers.add', input)
    addBusy = false
    if (!r.ok) return void (addErr = r.error?.message ?? t('common.failed'))
    addOpen = false
    await conn.providers.refresh()
    const id = String(r.output.id)
    const host = (conn.providers.data?.web_hosts ?? []).find((h: any) => h.kind === v)
    if (host?.keyless) toast('ok', t('conn.added', { id: conn.provName(id) }))
    else needskey(id)
  }
</script>

<Dialog bind:open={addOpen} title={t('conn.add_provider')} description={t('conn.add_desc')} size="lg">
  <div class="stack">
    {#each [['model', conn.providers.data?.hosts ?? []], ['web', conn.providers.data?.web_hosts ?? []]] as [g, hosts] (g)}
      <div class="section-title">{t(`conn.group.${g}`)}</div>
      <div class="hosts">
        {#each hosts as h ((h.api ?? h.kind) + h.id)}
          {@const sel = g === 'model' ? `host:${h.id}` : `kind:${h.kind}`}
          <label class="host" class:on={addSel === sel} class:dim={present(sel)}>
            <input type="radio" name="host" value={sel} bind:group={addSel} disabled={present(sel)} />
            <span><strong class="small">{h.name}</strong>{#if present(sel)}<span class="xs muted"> · {t('conn.added_already')}</span>{:else if g === 'model' && hostAccounts(h.id).length}<span class="xs muted"> · {t('conn.accounts_exist', { n: hostAccounts(h.id).length, default: defaultExists(h.id) ? t('conn.account_default_exists') : t('conn.account_default_absent') })}</span>{/if}<br /><span class="xs muted">{g === 'model' ? t(has(`conn.host_note.${h.id}`) ? `conn.host_note.${h.id}` : `conn.host_note.${h.api}`) : t(`tool.prov_note.${h.kind}`)}</span></span>
          </label>
        {/each}
        {#if g === 'model'}
          <label class="host" class:on={addSel === 'custom'}>
            <input type="radio" name="host" value="custom" bind:group={addSel} />
            <span><strong class="small">{t('conn.custom')}</strong><br /><span class="xs muted">{t('conn.host_note.compatible')}</span></span>
          </label>
        {/if}
      </div>
    {/each}
    {#if addSel.startsWith('host:')}
      {@const hostID = addSel.slice(5)}
      <Field id="aid" label={t('conn.account_id')} hint={defaultExists(hostID) ? t('conn.account_id_hint_required', { default: hostID, example: `${hostID}-backup` }) : t('conn.account_id_hint_optional', { default: hostID })}>{#snippet children({ id, describedby })}<Input {id} aria-describedby={describedby} bind:value={addId} placeholder={defaultExists(hostID) ? `${hostID}-backup` : hostID} mono autocomplete="off" />{/snippet}</Field>
    {/if}
    {#if addSel === 'custom'}
      <Field id="aapi" label={t('conn.custom_api')} hint={t(`conn.custom_api_hint.${addAPI}`)}>{#snippet children({ id, describedby })}<Select {id} aria-describedby={describedby} bind:value={addAPI} options={customAPIs} />{/snippet}</Field>
      <div class="form-grid">
        <Field id="aid" label={t('conn.custom_id')} hint={t('conn.custom_id_hint')}>{#snippet children({ id, describedby })}<Input {id} aria-describedby={describedby} bind:value={addId} placeholder="deepseek" mono />{/snippet}</Field>
        <Field id="aurl" label={t('conn.custom_url')} hint={t(addAPI === 'anthropic' ? 'conn.custom_url_hint_anthropic' : 'conn.custom_url_hint')}>{#snippet children({ id, describedby })}<Input {id} aria-describedby={describedby} bind:value={addURL} placeholder={addAPI === 'anthropic' ? 'https://api.example.com/anthropic' : 'https://api.deepseek.com/v1'} mono type="url" />{/snippet}</Field>
      </div>
    {/if}
    {#if addErr}<p class="small err" role="alert">{addErr}</p>{/if}
  </div>
  {#snippet footer()}
    <Button variant="ghost" onclick={() => (addOpen = false)}>{t('common.cancel')}</Button>
    <Button variant="primary" icon={I.Plus} loading={addBusy} disabled={!addSel} onclick={addProvider}>{t('conn.add')}</Button>
  {/snippet}
</Dialog>

<style>
  .hosts {
    display: grid;
    gap: var(--s-2);
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 240px), 1fr));
  }
  .host {
    display: flex;
    gap: 10px;
    align-items: flex-start;
    padding: 10px 12px;
    border-radius: var(--r-lg);
    background: var(--surface);
    box-shadow: var(--shadow-border);
    cursor: pointer;
  }
  .host.on {
    box-shadow: 0 0 0 2px var(--accent);
  }
  .host.dim {
    opacity: 0.6;
    cursor: default;
  }
  .host input {
    margin-top: 3px;
    accent-color: var(--accent);
  }
  .err {
    color: var(--danger);
  }
</style>
