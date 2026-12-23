// How a room is named on screen. Discord gives "___hidden___" for a channel the bot cannot see, and a
// room whose name is not known falls back to its number; neither says what the room is. One helper names
// every room in every picker and list: the channel's own name when there is one, else a plain label with
// the end of its ID, always with the server it belongs to.

export type RoomWords = {
  /** "Channel the bot cannot see …123456" */
  hidden: (tail: string) => string
  /** "Room …123456": the lists that name rooms are not here yet */
  room: (tail: string) => string
  /** "Server …123456" */
  server: (tail: string) => string
  /** the group of rooms imported from KakaoTalk */
  kakao: string
}

export type RoomItem = { key: string; label: string; hidden: boolean; server: string; /** the server's ID; empty for the KakaoTalk imports */ guild: string; kind: 'discord' | 'kakao'; count: number }

/** The last six characters of an ID: enough to tell two rooms apart, short enough to read. */
export const tail = (id: string): string => (id.length > 6 ? id.slice(-6) : id)

/** A name that names nothing: blank, the placeholder Discord sends for a channel the bot cannot see, or (when the
 * ID is given) the ID itself, which is what the list shows for a room whose name is not known. A real name made of
 * digits ("2024") is a name. */
export function placeholderName(name: string | null | undefined, id?: string): boolean {
  const n = (name ?? '').trim().replace(/^#/, '')
  return n === '' || /^_+hidden_*$/i.test(n) || /^_{3,}$/.test(n) || (!!id && n === id)
}

/** The channel's label: "#name"; the plain "cannot see" label with the ID's tail for a blank or placeholder name;
 * and "#<ID>" (not hidden) for a room whose name fell back to its ID, which is a room the bot is not connected to. */
export function channelLabel(name: string | null | undefined, id: string, w: Pick<RoomWords, 'hidden'>): { label: string; hidden: boolean } {
  const n = (name ?? '').trim().replace(/^#/, '')
  if (id && n === id) return { label: `#${id}`, hidden: false }
  if (placeholderName(n)) return { label: w.hidden(tail(id)), hidden: true }
  return { label: `#${n}`, hidden: false }
}

/** A server's name, or "Server …tail" when it is only an ID (or a placeholder). */
export function serverLabel(name: string | null | undefined, id: string, w: Pick<RoomWords, 'server'>): string {
  const n = (name ?? '').trim()
  return n && !placeholderName(n, id) ? n : w.server(tail(id))
}

/** "discord:<server>:<channel>" → its two IDs; anything else (kakao:…) is null. */
export function parseRoomKey(key: string): { guild: string; channel: string } | null {
  const m = /^discord:([^:]+):([^:]+)$/.exec(key)
  return m ? { guild: m[1], channel: m[2] } : null
}

type Blocks = { source_room: string; label?: string; platform?: string; message_count?: number; own_channel?: { guild_id: string; channel_id: string; guild_name?: string; name?: string }; channels?: { guild_id: string; channel_id: string; guild_name?: string; name?: string }[] }
type Channels = { /** the bot is connected: only then the list has every room it sees */ live?: boolean; guilds?: { id: string; name?: string }[]; channels?: { guild_id: string; id: string; name?: string }[] } | undefined

const guildName = (channels: Channels, g: string) => channels?.guilds?.find((x) => x.id === g)?.name
/** A channel's name in the channel list; `g` may be empty, a channel's ID is unique. */
const channelName = (channels: Channels, g: string, c: string) => channels?.channels?.find((x) => x.id === c && (!g || x.guild_id === g))?.name
/** The label of a channel by the name a list has for it. Without one the bot cannot see the channel, but only a list
 * that is here (`known`) and was made while the bot is connected can say so; otherwise it is "Room …tail". */
const namedLabel = (name: string | undefined, id: string, w: RoomWords, channels: Channels, known = !!channels): { label: string; hidden: boolean } =>
  name || (known && channels?.live !== false) ? channelLabel(name, id, w) : { label: w.room(tail(id)), hidden: false }

/** Every room with memory, named: from the block list, with the channel and server names Discord gave. */
export function roomItems(blocks: Blocks[] | undefined, channels: Channels, w: RoomWords): RoomItem[] {
  const out: RoomItem[] = []
  for (const b of blocks ?? []) {
    const key = b.source_room
    const ids = parseRoomKey(key)
    if (!ids || b.platform === 'kakao') {
      out.push({ key, label: b.label || key, hidden: false, server: w.kakao, guild: '', kind: 'kakao', count: b.message_count ?? 0 })
      continue
    }
    const own = b.own_channel ?? (b.channels ?? []).find((c) => c.guild_id === ids.guild && c.channel_id === ids.channel)
    const { label, hidden } = namedLabel(channelName(channels, ids.guild, ids.channel) ?? own?.name, ids.channel, w, channels)
    out.push({ key, label, hidden, server: serverLabel(guildName(channels, ids.guild) || own?.guild_name, ids.guild, w), guild: ids.guild, kind: 'discord', count: b.message_count ?? 0 })
  }
  return out
}

/** The name of a room key (a search hit's source): from the named rooms, else from Discord's channel list. A room in
 * neither is one the bot cannot see, but only when both lists are here (`known`). */
export function roomName(key: string, items: RoomItem[], w: RoomWords, channels?: Channels, known = true): { label: string; server: string } {
  const hit = items.find((r) => r.key === key)
  if (hit) return { label: hit.label, server: hit.server }
  const ids = parseRoomKey(key)
  if (!ids) return { label: key.replace(/^kakao:/, '') || key, server: w.kakao }
  const { label } = namedLabel(channelName(channels, ids.guild, ids.channel), ids.channel, w, channels, known)
  return { label, server: serverLabel(guildName(channels, ids.guild), ids.guild, w) }
}

/** One channel by the name the caller has, else by the channel list's. */
export function channelByID(name: string | null | undefined, id: string, w: RoomWords, channels: Channels): { label: string; hidden: boolean } {
  return namedLabel(name || channelName(channels, '', id), id, w, channels)
}

export type RoomGroup = { id: string; server: string; kind: 'discord' | 'kakao'; items: RoomItem[]; emptyHidden: number }

/** Rooms by server (Discord servers by name, the KakaoTalk imports last), the ones with no messages left out
 * unless asked for, narrowed by a typed filter on the room or server name. A group is one server by its ID, so two
 * servers with the same name stay two groups; their names then carry the end of the server's ID. */
export function groupRooms(items: RoomItem[], opts: { showEmpty: boolean; filter: string }): RoomGroup[] {
  const f = opts.filter.trim().toLowerCase()
  const idsByName = new Map<string, Set<string>>()
  for (const r of items) if (r.kind === 'discord') idsByName.set(r.server, (idsByName.get(r.server) ?? new Set()).add(r.guild))
  const by = new Map<string, RoomGroup>()
  for (const r of items) {
    if (f && !`${r.label} ${r.server}`.toLowerCase().includes(f)) continue
    const k = `${r.kind}:${r.guild || r.server}`
    let g = by.get(k)
    if (!g) {
      const dup = r.kind === 'discord' && (idsByName.get(r.server)?.size ?? 0) > 1
      by.set(k, (g = { id: k, server: dup ? `${r.server} …${tail(r.guild)}` : r.server, kind: r.kind, items: [], emptyHidden: 0 }))
    }
    if (r.count === 0 && !opts.showEmpty) g.emptyHidden++
    else g.items.push(r)
  }
  const groups = [...by.values()].filter((g) => g.items.length || g.emptyHidden)
  for (const g of groups) g.items.sort((a, b) => Number(a.hidden) - Number(b.hidden) || b.count - a.count || a.label.localeCompare(b.label))
  return groups.sort((a, b) => (a.kind === b.kind ? a.server.localeCompare(b.server) : a.kind === 'kakao' ? 1 : -1))
}
