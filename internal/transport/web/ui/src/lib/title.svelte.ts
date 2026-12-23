// The browser tab, history and screen readers name a page by its document title ("Tools · Masamong"),
// so each page sets it while it is on screen; leaving it restores the plain app name.
import { tick, untrack } from 'svelte'
import { t } from './i18n.svelte'

/** The name of the page on screen; the main area carries it, so focus landing there says which page it is. */
export const pageName = $state<{ value: string }>({ value: '' })
let pending: ReturnType<typeof setTimeout> | null = null

const focusMain = () => {
  if (pending === null) return
  clearTimeout(pending)
  pending = null
  document.getElementById('main')?.focus({ preventScroll: true })
}

/** After a move to another page: the focus goes to the main area once the new page has named it (its code may still
 * be loading), or after a second when no page does. */
export function focusPage() {
  if (pending !== null) clearTimeout(pending)
  // the old page's name must not be read for the new one
  document.getElementById('main')?.blur()
  pending = setTimeout(focusMain, 1000)
}

export function useTitle(get: () => string | undefined) {
  $effect(() => {
    const page = get()?.trim()
    const name = t('app.name')
    document.title = page ? `${page} · ${name}` : name
    untrack(() => (pageName.value = page ?? ''))
    if (pending !== null) void tick().then(focusMain)
    return () => {
      document.title = name
      pageName.value = ''
    }
  })
}
