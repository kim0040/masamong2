// Connecting a memory block to a room and disconnecting it, the same on every page that lists them. Disconnecting is
// undone from its message. A block that is gone cannot be connected again: the page asks before it calls this.
import { call } from './api.svelte'
import { toast } from './toast.svelte'
import { t } from './i18n.svelte'

export type Link = { guild_id: string; channel_id: string; block_id: string }
/** What the messages call the two: the block's label and the room's ("#general"). */
export type LinkNames = { block: string; channel: string }

export async function attachBlock(link: Link, names: LinkNames, refresh: () => unknown): Promise<boolean> {
  const r = await call('channels.view.attach', link)
  if (r.ok) toast('ok', t('connect.attached', names))
  else toast('error', t('connect.failed', { n: 1 }), r.error?.message)
  void refresh()
  return r.ok
}

export async function detachBlock(link: Link, names: LinkNames, refresh: () => unknown, gone = false): Promise<boolean> {
  const r = await call('channels.view.detach', link)
  if (r.ok) toast('ok', t('connect.detached', names), undefined, gone ? undefined : { label: t('common.undo'), run: () => void attachBlock(link, names, refresh) })
  else toast('error', t('common.failed'), r.error?.message)
  void refresh()
  return r.ok
}
