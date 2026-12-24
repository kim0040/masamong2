/** use:unfold={wish} on a <details> that the page sometimes opens by itself: it opens when the wish comes up and folds when
 * the wish is over, unless the reader has used it meanwhile. From then on it is theirs. (open={wish} is written again
 * whenever anything near it changes, and folds the part under the reader's hands.) */
export function unfold(el: HTMLDetailsElement, wish: boolean) {
  let was = false
  let mine = false // the page opened it, and nobody has touched it since
  const theirs = () => (mine = false)
  const follow = (now: boolean) => {
    if (now === was) return
    was = now
    if (now && !el.open) el.open = mine = true
    else if (!now && mine) el.open = mine = false
  }
  el.addEventListener('click', theirs)
  follow(wish)
  return { update: follow, destroy: () => el.removeEventListener('click', theirs) }
}
