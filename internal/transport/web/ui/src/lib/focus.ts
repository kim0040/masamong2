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

/** A button that is gone with what it did takes the focus with it: reading and Tab go on at the element with this ID,
 * where what came of it stands. "pressed" is what had the focus when it started; nobody who moved on is called back. */
export async function focusAfter(pressed: Element | null, ...ids: string[]) {
  await tick()
  if (!pressed || pressed.isConnected || (document.activeElement && document.activeElement !== document.body)) return
  for (const id of ids) {
    const el = document.getElementById(id)
    if (el) return el.focus()
  }
}
