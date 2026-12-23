<script lang="ts">
  import { dismiss, type Toast } from '../lib/toast.svelte'
  import { CircleCheck, CircleAlert, Info, TriangleAlert, X } from '../lib/icons'
  import { t } from '../lib/i18n.svelte'
  // One message, in the page's stack or inside the open dialog.
  let { ts }: { ts: Toast } = $props()
  const icons = { ok: CircleCheck, error: CircleAlert, info: Info, warn: TriangleAlert }
  const Icon = $derived(icons[ts.kind])
</script>

<div class="toast {ts.kind}">
  <span class="ic"><Icon size={18} aria-hidden="true" /></span>
  <div class="txt">
    <strong>{ts.title}</strong>
    {#if ts.body}<p>{ts.body}</p>{/if}
    {#if ts.action}<button type="button" class="act" onclick={() => { ts.action?.run(); dismiss(ts.id) }}>{ts.action.label}</button>{/if}
  </div>
  <button type="button" class="x" aria-label={t('common.dismiss')} onclick={() => dismiss(ts.id)}><X size={16} aria-hidden="true" /></button>
</div>

<style>
  .toast {
    pointer-events: auto;
    display: flex;
    gap: var(--s-3);
    align-items: flex-start;
    padding: 12px 12px 12px 14px;
    border-radius: var(--r-lg);
    background: var(--surface);
    box-shadow: var(--shadow-pop);
  }
  .ic {
    display: flex;
    padding-top: 1px;
  }
  .ok .ic {
    color: var(--ok);
  }
  .error .ic {
    color: var(--danger);
  }
  .warn .ic {
    color: var(--warn);
  }
  .info .ic {
    color: var(--info);
  }
  .txt {
    flex: 1;
    min-width: 0;
    font-size: var(--text-sm);
  }
  .txt p {
    color: var(--text-muted);
    margin-top: 2px;
    overflow-wrap: anywhere;
  }
  .act {
    margin-top: 6px;
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent-text);
    font-weight: 600;
    cursor: pointer;
  }
  .x {
    display: grid;
    place-items: center;
    width: 28px;
    height: 28px;
    border: 0;
    border-radius: var(--r-sm);
    background: none;
    color: var(--text-muted);
    cursor: pointer;
  }
  .x:hover {
    background: var(--surface-2);
  }
</style>
