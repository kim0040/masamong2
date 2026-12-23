// The browser tab, history and screen readers name a page by its document title ("Tools · Masamong"),
// so each page sets it while it is on screen; leaving it restores the plain app name.
import { tick, untrack } from 'svelte'
import { t } from './i18n.svelte'

/** The name of the page on screen; the main area carries it, so focus landing there says which page it is. While a
 * move is waiting for the new page it is not said (moving): it is still the old page's. */
export const pageName = $state<{ value: string; moving: boolean }>({ value: '', moving: false })
let timer: ReturnType<typeof setTimeout> | undefined
let moves = 0 // counts the moves, to tell the page that was on screen from the one that comes
let gone = false // the old page has left the screen
let late = false // the wait is over, the old page is still there

const focusMain = () => {
  if (!pageName.moving) return
  clearTimeout(timer)
  pageName.moving = false
  // after the label is on the element: focus events say what the element is called at that moment
  void tick().then(() => {
    const main = document.getElementById('main')
    main?.blur() // a menu or a dialog may have given it the focus already
    main?.focus({ preventScroll: true })
  })
}

/** After a move to another page: the focus goes to the main area once the new page has named it, however long its
 * code takes. A new page that names nothing gets it a second after the old one has left. */
export function focusPage() {
  moves++
  gone = late = false
  pageName.moving = true
  document.getElementById('main')?.blur()
  clearTimeout(timer)
  timer = setTimeout(() => {
    if (gone) focusMain()
    else late = true
  }, 1000)
}

export function useTitle(get: () => string | undefined) {
  const born = moves
  $effect(() => {
    const page = get()?.trim()
    const name = t('app.name')
    document.title = page ? `${page} · ${name}` : name
    untrack(() => (pageName.value = page ?? ''))
    untrack(() => {
      if (born === moves && pageName.moving) void tick().then(focusMain)
    })
    return () => {
      document.title = name
      pageName.value = ''
    }
  })
  // reads nothing, so it runs its cleanup only when the page leaves the screen
  $effect(() => () => {
    if (born === moves) return
    gone = true
    if (late) timer = setTimeout(focusMain, 1000)
  })
}
