<script lang="ts">
  import { tick, untrack } from 'svelte'
  import { fly } from 'svelte/transition'
  import { t } from '../lib/i18n.svelte'
  import { barHeight } from '../lib/barheight'
  import { motionAllowed } from '../lib/prefs.svelte'
  import { setNavigationGuard } from '../lib/router.svelte'
  import Button from './Button.svelte'
  import Confirm from './Confirm.svelte'
  import * as I from '../lib/icons'
  // Shown while a form has unsaved edits. Leaving the page asks first.
  let { count, onsave, onreset, saving = false, note }: { count: number; onsave: () => void; onreset: () => void; saving?: boolean; note?: string } = $props()
  const d = $derived(motionAllowed() ? 1 : 0)
  // leaving asks in the console's own dialog (a native confirm() looks foreign and is not translated)
  let leaveOpen = $state(false)
  let pending: ((ok: boolean) => void) | null = null
  const ask = () => new Promise<boolean>((resolve) => ((pending = resolve), (leaveOpen = true)))
  $effect(() => {
    if (!leaveOpen && pending) {
      pending(false)
      pending = null
    }
  })
  function leave() {
    onreset() // the edits are dropped also when the next address shows this same page (?tab=)
    pending?.(true)
    pending = null
  }
  // Said once, when the first change appears: the bar itself comes after all of the page, where a screen reader
  // does not look, and repeating it on every keystroke would talk over the typing.
  let announcement = $state('')
  const dirty = $derived(count > 0)
  $effect(() => {
    const now = dirty
    untrack(() => (announcement = now ? t('savebar.count', { n: count }) : ''))
  })
  // the bar is fixed over the page: the page keeps that much room free below (lib/barheight.ts)
  let bar = $state<HTMLDivElement>()
  $effect(() => {
    if (bar && count > 0) return barHeight(bar)
  })
  // Saving or undoing removes the bar together with the button that had the focus. For a keyboard (or a screen
  // reader, which also clicks with no pointer: detail 0) the focus goes back to the control edited last, or to the
  // page, instead of the top of the document. A mouse or a finger keeps the page where it is scrolled to.
  let edited: HTMLElement | null = null
  function remember(e: Event) {
    const el = e.target as HTMLElement
    if (el.closest('main') && !el.closest('dialog') && !bar?.contains(el)) edited = el
  }
  // Kept here and not asked of the bar when it goes: without the closing animation it is already gone by then.
  let held = false
  let byKeys = false
  function barFocus(e: FocusEvent) {
    held = true
    byKeys = (e.target as HTMLElement).matches(':focus-visible')
  }
  function barClick(e: MouseEvent) {
    held = true
    byKeys = e.detail === 0
  }
  // no relatedTarget: the button was disabled while saving, or removed
  function barBlur(e: FocusEvent) {
    if (e.relatedTarget && !bar?.contains(e.relatedTarget as Node)) held = false
  }
  $effect.pre(() => {
    if (count > 0 || !held) return
    held = false
    if (!byKeys) return
    const was = bar
    void tick().then(() => {
      const now = document.activeElement
      if (now && now !== document.body && !was?.contains(now)) return // the focus already went somewhere else
      if (edited?.isConnected) edited.focus()
      if (!edited?.isConnected || document.activeElement !== edited) document.getElementById('main')?.focus({ preventScroll: true })
    })
  })
  $effect(() => {
    if (count > 0) {
      setNavigationGuard(ask)
      return () => {
        setNavigationGuard(null)
      }
    }
  })
</script>

<svelte:document oninput={remember} onchange={remember} />

<p class="sr-only" role="status">{announcement}</p>
<Confirm bind:open={leaveOpen} title={t('savebar.leave_title')} body={t('savebar.leave')} confirmLabel={t('savebar.leave_confirm')} onconfirm={leave} />
{#if count > 0}
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions (only notes how the buttons inside were pressed) -->
  <div class="sb" bind:this={bar} role="region" aria-label={t('savebar.label')} onfocusin={barFocus} onfocusout={barBlur} onclickcapture={barClick} in:fly={{ y: 24, duration: 260 * d }} out:fly={{ y: 12, duration: 150 * d }}>
    <span class="dot" aria-hidden="true"></span>
    <span class="txt"><strong>{t('savebar.count', { n: count })}</strong>{#if note}<span class="note">{note}</span>{/if}</span>
    <Button variant="ghost" size="sm" icon={I.Undo2} onclick={onreset} disabled={saving}>{t('savebar.reset')}</Button>
    <Button variant="primary" size="sm" icon={I.Save} onclick={onsave} loading={saving}>{t('savebar.save')}</Button>
  </div>
{/if}

<style>
  .sb {
    position: fixed;
    z-index: 55;
    left: 50%;
    bottom: calc(var(--s-5) + env(safe-area-inset-bottom));
    translate: -50% 0;
    display: flex;
    align-items: center;
    gap: var(--s-2);
    width: max-content;
    max-width: calc(100vw - 32px);
    padding: 8px 8px 8px 16px;
    border-radius: 999px;
    background: var(--surface);
    box-shadow: var(--shadow-pop);
  }
  .dot {
    width: 8px;
    height: 8px;
    border-radius: 999px;
    background: var(--accent);
    animation: pulse-dot 1.6s var(--ease) infinite;
  }
  @keyframes pulse-dot {
    50% {
      scale: 1.4;
      opacity: 0.6;
    }
  }
  .txt {
    display: flex;
    flex-direction: column;
    font-size: var(--text-sm);
    margin-inline-end: var(--s-3);
  }
  .note {
    font-size: var(--text-xs);
    color: var(--text-muted);
  }
</style>
