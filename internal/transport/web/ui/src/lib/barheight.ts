/** A bar fixed over the bottom of the page publishes what it covers as --savebar-h (global.css): a focused field
 * scrolls clear of it, the page keeps that room free and messages stack above it. The phone's home indicator, which
 * the bar sits above, is part of it. Returns what takes it away again. */
export function barHeight(el: HTMLElement) {
  const style = document.documentElement.style
  const set = () => style.setProperty('--savebar-h', `calc(${el.offsetHeight}px + var(--s-5) + env(safe-area-inset-bottom))`)
  const watch = new ResizeObserver(set)
  watch.observe(el)
  set()
  // Safari does not know scroll-padding when Tab moves the focus: a field in the window but under the bar stays there
  const clear = (e: KeyboardEvent) => {
    const at = document.activeElement
    if (e.key !== 'Tab' || !at || el.contains(at) || at.closest('dialog')) return
    const { top, bottom } = at.getBoundingClientRect()
    const under = bottom - el.getBoundingClientRect().top
    if (under > 0) scrollBy(0, Math.min(under + 16, Math.max(0, top - 16)))
  }
  document.addEventListener('keyup', clear)
  return () => {
    watch.disconnect()
    document.removeEventListener('keyup', clear)
    style.removeProperty('--savebar-h')
  }
}
