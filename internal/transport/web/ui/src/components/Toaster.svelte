<script lang="ts">
  import { flip } from 'svelte/animate'
  import { fly, fade } from 'svelte/transition'
  import { toasts, inDialog } from '../lib/toast.svelte'
  import ToastItem from './ToastItem.svelte'
  import { motionAllowed } from '../lib/prefs.svelte'
  const d = $derived(motionAllowed() ? 1 : 0)
</script>

<div class="toaster">
  <!-- two live regions that are always there: failures interrupt, the rest waits its turn -->
  <div class="stack-t" role="alert">
    {#each toasts.filter((x) => x.kind === 'error' && !inDialog(x)) as ts (ts.id)}
      <div animate:flip={{ duration: 220 * d }} in:fly={{ y: 16, duration: 260 * d }} out:fade={{ duration: 150 * d }}><ToastItem {ts} /></div>
    {/each}
  </div>
  <div class="stack-t" role="status">
    {#each toasts.filter((x) => x.kind !== 'error' && !inDialog(x)) as ts (ts.id)}
      <div animate:flip={{ duration: 220 * d }} in:fly={{ y: 16, duration: 260 * d }} out:fade={{ duration: 150 * d }}><ToastItem {ts} /></div>
    {/each}
  </div>
</div>

<style>
  .toaster {
    position: fixed;
    z-index: 80;
    inset-inline-end: var(--s-4);
    /* above the save bar while there is one (SaveBar.svelte): a message must not cover Save */
    bottom: calc(var(--s-4) + var(--savebar-h, 0px) + env(safe-area-inset-bottom));
    display: flex;
    flex-direction: column;
    gap: var(--s-2);
    width: min(380px, calc(100vw - 32px));
    pointer-events: none;
  }
  .stack-t {
    display: flex;
    flex-direction: column;
    gap: var(--s-2);
  }
</style>
