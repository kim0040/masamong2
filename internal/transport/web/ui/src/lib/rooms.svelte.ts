// The named rooms for a page that shows or picks rooms (see rooms.ts). Call it while a component is built: a part of the
// page takes the names of the page around it, so that opening a conversation or a dialog does not load them again.
import { getContext, setContext } from 'svelte'
import { t } from './i18n.svelte'
import { resource } from './resource.svelte'
import { roomItems, roomName, channelByID, channelLabel, serverLabel, placeholderName, type RoomItem, type RoomWords } from './rooms'

export const roomWords = (): RoomWords => ({
  hidden: (tail) => t('rp.hidden', { tail }),
  room: (tail) => t('rp.room', { tail }),
  server: (tail) => t('rp.server', { tail }),
  kakao: t('rp.kakao'),
})

type Rooms = ReturnType<typeof readRooms>
const around = Symbol('rooms')

export const useRooms = (): Rooms => getContext<Rooms | undefined>(around) ?? setContext(around, readRooms())

function readRooms() {
  const blocks = resource<any>('memory.blocks.list', () => ({}), { live: ['memory', 'config'] })
  const channels = resource<any>('channels.list', () => ({}), { live: ['config', 'discord'] })
  const items = $derived<RoomItem[]>(roomItems(blocks.data?.blocks, channels.data, roomWords()))
  return {
    get items() {
      return items
    },
    get ready() {
      return !!blocks.data
    },
    /** a room key (a search hit's source) as a name and its server */
    name: (key: string) => roomName(key, items, roomWords(), channels.data, !!blocks.data && !!channels.data),
    /** one Discord channel by the names Discord gave */
    channel: (name: string | undefined, id: string) => channelByID(name, id, roomWords(), channels.data),
    server: (name: string | undefined, id: string) => serverLabel(name, id, roomWords()),
    /** a block's title: a Discord block named after a channel Discord hides gets the plain label; a name the operator chose stays */
    block: (b: { label?: string; platform?: string; own_channel?: { channel_id: string } }) =>
      b.platform === 'discord' && b.own_channel && placeholderName((b.label ?? '').replace(/^#/, ''), b.own_channel.channel_id) ? channelLabel('', b.own_channel.channel_id, roomWords()).label : (b.label ?? ''),
  }
}
