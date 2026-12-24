// The room entries of the command palette.
import { channelLabel, serverLabel, type RoomWords } from './rooms'

export type RoomEntry = { id: string; label: string; hint: string; keywords: string; href: string }

/** Every room of the channel list by its name, with its server's; found by either name or either ID. */
export function roomEntries(channels: { guilds?: { id: string; name?: string }[]; channels?: { guild_id: string; id: string; name?: string }[] } | undefined, w: RoomWords): RoomEntry[] {
  const servers = new Map((channels?.guilds ?? []).map((g) => [g.id, g.name]))
  return (channels?.channels ?? []).map((c) => ({
    id: `r${c.guild_id}:${c.id}`,
    label: channelLabel(c.name, c.id, w).label,
    hint: serverLabel(servers.get(c.guild_id), c.guild_id, w),
    keywords: `${c.guild_id} ${c.id}`,
    href: `/rooms/${c.guild_id}/${c.id}`,
  }))
}
