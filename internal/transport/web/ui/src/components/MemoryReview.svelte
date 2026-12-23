<script lang="ts">
  // What the operator does about a piece of memory that was wrong: attach the right version, or leave the piece out of
  // the search. The source messages are never edited. Opened by ask(); the Memory page and a turn's evidence share it.
  import { call } from '../lib/api.svelte'
  import { t } from '../lib/i18n.svelte'
  import { toast } from '../lib/toast.svelte'
  import { splitExcerpt } from '../lib/discordtext'
  import Dialog from './Dialog.svelte'
  import DiscordText from './DiscordText.svelte'
  import Field from './Field.svelte'
  import Input from './Input.svelte'
  import TextArea from './TextArea.svelte'
  import Button from './Button.svelte'
  type Kind = 'exclude' | 'correct'
  let { onsaved }: { onsaved?: (leaf: string, kind: Kind, note: string) => void } = $props()
  let piece = $state<{ doc_id: string; excerpt?: string } | null>(null)
  let kind = $state<Kind>('correct')
  let note = $state('')
  let open = $state(false)
  let busy = $state(false)
  export function ask(hit: { doc_id: string; excerpt?: string }, what: Kind, before = '') {
    piece = hit
    kind = what
    note = before
    open = true
  }
  async function save() {
    if (!piece) return
    busy = true
    const r = await call('memory.review', { leaf_id: piece.doc_id, kind, note: note.trim() })
    busy = false
    if (!r.ok) return toast('error', t('common.failed'), r.error?.message)
    open = false
    toast('ok', kind === 'exclude' ? t('memory.excluded') : t('memory.corrected'))
    onsaved?.(piece.doc_id, kind, note.trim())
  }
</script>

<Dialog bind:open title={kind === 'exclude' ? t('memory.exclude_title') : t('memory.correct_title')} description={kind === 'exclude' ? t('memory.exclude_desc') : t('memory.correct_desc')}>
  <div class="stack">
    {#if piece?.excerpt}<pre class="quote small"><DiscordText text={splitExcerpt(piece.excerpt).body.slice(0, 600)} /></pre>{/if}
    {#if kind === 'correct'}
      <Field id="rv-note" label={t('memory.correct_note')} hint={t('memory.correct_note_hint')}>{#snippet children({ id, describedby })}<TextArea {id} aria-describedby={describedby} bind:value={note} rows={3} maxlength={1000} />{/snippet}</Field>
    {:else}
      <Field id="rv-why" label={t('memory.exclude_note')}>{#snippet children({ id })}<Input {id} bind:value={note} maxlength={300} />{/snippet}</Field>
    {/if}
  </div>
  {#snippet footer()}
    <Button variant="ghost" onclick={() => (open = false)}>{t('common.cancel')}</Button>
    <Button variant={kind === 'exclude' ? 'danger' : 'primary'} loading={busy} disabled={kind === 'correct' && !note.trim()} onclick={save}>{kind === 'exclude' ? t('memory.exclude') : t('memory.correct')}</Button>
  {/snippet}
</Dialog>

<style>
  .quote {
    margin: 0;
    padding: 10px 12px;
    border-radius: var(--r);
    background: var(--surface-2);
    font-family: var(--font);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    max-height: 180px;
    overflow: auto;
  }
</style>
