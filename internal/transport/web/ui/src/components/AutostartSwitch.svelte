<script lang="ts">
  // Starting with the computer: the switch, and what this system says about it (Maintenance and the end of the setup).
  import { call, can } from '../lib/api.svelte'
  import { t } from '../lib/i18n.svelte'
  import type { Resource } from '../lib/resource.svelte'
  import { toast } from '../lib/toast.svelte'
  import Switch from './Switch.svelte'
  import * as I from '../lib/icons'

  let { autostart, quiet = false }: { /** runtime.autostart */ autostart: Resource<any>; /** the switch itself says that it worked */ quiet?: boolean } = $props()
  const a = $derived(autostart.data?.autostart)
  let busy = $state(false)
  let failed = $state('') // stays on the page: it can hold a line to copy
  async function set(on: boolean) {
    busy = true
    failed = ''
    const r = await call('runtime.autostart.set', { enabled: on })
    busy = false
    if (!r.ok) failed = r.error?.message || t('common.failed')
    else if (!quiet) toast('ok', on ? t('maint.autostart_on') : t('maint.autostart_off'))
    void autostart.refresh()
  }
</script>

{#if a}
  <Switch checked={a.enabled} disabled={busy || !can('runtime.autostart.set')} label={t(a.method === 'systemd' ? 'maint.autostart_switch_server' : 'maint.autostart_switch')} hint={t(`maint.autostart_method.${a.method}`)} onchange={set} />
  {#if a.note}<p class="xs note break">{a.note}</p>{/if}
  {#if failed}<div class="callout danger" role="alert"><span class="ic"><I.TriangleAlert size={16} /></span><span class="break">{failed}</span></div>{/if}
  {#if autostart.data.notice}<div class="callout" class:warn={a.linger !== 'unknown'}><span class="ic"><I.Info size={16} /></span><span class="break">{autostart.data.notice}</span></div>{/if}
{/if}

<style>
  .note {
    margin: 0;
    color: var(--warn);
  }
</style>
