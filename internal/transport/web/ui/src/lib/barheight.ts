/** A bar fixed over the bottom of the page publishes what it covers as --savebar-h (global.css): a focused field
 * scrolls clear of it, the page keeps that room free and messages stack above it. The phone's home indicator, which
 * the bar sits above, is part of it. Returns what takes it away again. */
export function barHeight(el: HTMLElement) {
  const style = document.documentElement.style
  const set = () => style.setProperty('--savebar-h', `calc(${el.offsetHeight}px + var(--s-5) + env(safe-area-inset-bottom))`)
  const watch = new ResizeObserver(set)
  watch.observe(el)
  set()
  return () => {
    watch.disconnect()
    style.removeProperty('--savebar-h')
  }
}
