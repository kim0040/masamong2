<script lang="ts">
  // Starting with the computer: the switch, and what this system says about it (Maintenance and the end of the setup).
  import { call, can } from '../lib/api.svelte'
  import { t } from '../lib/i18n.svelte'
  import type { Resource } from '../lib/resource.svelte'
  import { toast } from '../lib/toast.svelte'
  import Switch from './Switch.svelte'
  import * as I from '../lib/icons'

  let { autostart }: { autostart: Resource<any> } = $props() // runtime.autostart
  const a = $derived(autostart.data?.autostart)
  let busy = $state(false)
  async function set(on: boolean) {
    busy = true
    const r = await call('runtime.autostart.set', { enabled: on })
    busy = false
    if (r.ok) toast('ok', on ? t('maint.autostart_on') : t('maint.autostart_off'))
    else toast('error', t('common.failed'), r.error?.message)
    void autostart.refresh()
  }
</script>

{#if a}
  <Switch checked={a.enabled} disabled={busy || !can('runtime.autostart.set')} label={t(a.method === 'systemd' ? 'maint.autostart_switch_server' : 'maint.autostart_switch')} hint={t(`maint.autostart_method.${a.method}`)} onchange={set} />
  {#if a.note}<p class="xs note break">{a.note}</p>{/if}
  {#if a.enabled && a.linger === 'off'}<div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('maint.autostart_linger')} <code>loginctl enable-linger</code></span></div>
  {:else if a.enabled && a.linger === 'unknown'}<div class="callout"><span class="ic"><I.Info size={16} /></span><span>{t('maint.autostart_linger_unknown')} <code>loginctl show-user --property=Linger $USER</code></span></div>{/if}
{/if}

<style>
  .note {
    margin: 0;
    color: var(--warn);
  }
</style>
