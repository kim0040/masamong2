<script lang="ts">
  // The end of the setup: what keeps the bot answering tomorrow, and how to come back to this console.
  import { t } from '../../lib/i18n.svelte'
  import { tp } from '../../lib/platform'
  import { resource } from '../../lib/resource.svelte'
  import AutostartSwitch from '../AutostartSwitch.svelte'

  const autostart = resource<any>('runtime.autostart')
  const a = $derived(autostart.data?.autostart)
  const onServer = $derived(a?.method === 'systemd') // no desktop: another computer looks at this page
</script>

<section>
  <h2>{t('setup.keep.title')}</h2>
  <p class="small">{t(onServer ? 'setup.keep.on_server' : 'setup.keep.on')}</p>
  {#if a?.supported}
    <AutostartSwitch {autostart} quiet />
    {#if !a.enabled}<p class="xs muted">{t('setup.keep.off_note')}</p>{/if}
  {/if}
  <p class="small">{onServer ? t('setup.keep.back_server') : t('setup.keep.back', { tray: tp('platform.tray') })}</p>
</section>

<style>
  section {
    display: grid;
    gap: var(--s-3);
    padding-top: var(--s-4);
    box-shadow: inset 0 1px 0 var(--border);
  }
  h2,
  p {
    margin: 0;
  }
  h2 {
    font-size: var(--text-sm);
    font-weight: 650;
  }
</style>
