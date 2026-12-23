import { tick } from 'svelte'

/** After a submit that was refused: the focus goes to the first control marked invalid, in the open dialog if there is
 * one. Its description is the error text, so a screen reader reads what is wrong with it. */
export async function focusFirstInvalid() {
  await tick()
  const dialogs = document.querySelectorAll('dialog[open]')
  const el = (dialogs[dialogs.length - 1] ?? document).querySelector<HTMLElement>('[aria-invalid="true"]')
  el?.closest('details')?.setAttribute('open', '')
  el?.focus()
}
