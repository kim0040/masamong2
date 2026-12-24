// What the first setup works out from the answers it gets: which rooms can be picked, what still keeps the bot
// from answering in the one that was, and what is left when somebody stops in the middle.
import { channelLabel, serverLabel, type RoomWords } from './rooms'
import type { Gate } from './whygates'

export type RoomChoice = { value: string; label: string; group?: string }
type Channel = { id: string; name?: string; guild_id: string; type?: string }

/** The rooms to pick from: the text channels the bot can see, under their server when there are several ("#general"
 * alone could be any of them). Those it cannot see are only counted: it could not answer there. */
export function roomChoices(channels: Channel[], servers: Record<string, string>, w: Pick<RoomWords, 'hidden' | 'server'>): { choices: RoomChoice[]; hidden: number } {
  const text = channels.filter((c) => c.type === 'text' || !c.type)
  const several = new Set(text.map((c) => c.guild_id)).size > 1
  const named = text.map((c) => ({ c, ...channelLabel(c.name, c.id, w) }))
  return {
    choices: named.filter((n) => !n.hidden).map(({ c, label }) => ({ value: c.id, label, group: several ? serverLabel(servers[c.guild_id], c.guild_id, w) : undefined })),
    hidden: named.filter((n) => n.hidden).length,
  }
}

/** What keeps the bot silent in the room that was just saved. "Commands only" and "off" are what the person chose. */
export const stillBlocked = (gates: Gate[] | undefined): Gate[] => (gates ?? []).filter((g) => g.blocks && !g.key.startsWith('respond_'))

/** Right after a restart the bot is not connected yet: worth another look before it is called a problem. */
export const onlyConnecting = (gates: Gate[]): boolean => gates.length > 0 && gates.every((g) => g.key === 'discord_down')

/** The names the bot listens to, with the name it has on Discord: people call it by what they see there. The first
 * name is also what the bot calls itself, so its Discord name goes first while nobody has chosen names. */
export function namesWith(names: string[], defaults: string[], onDiscord: string): string[] {
  const name = onDiscord.trim()
  if (!name || names.some((n) => n.trim().toLowerCase() === name.toLowerCase())) return names
  const untouched = names.length === defaults.length && names.every((n, i) => n === defaults[i])
  return (untouched ? [name, ...names] : [...names, name]).slice(0, 8)
}

/** What the setup is for: a bot without one of these cannot answer anybody in a server. */
export const needed = ['model', 'discord', 'room'] as const

/** Where the setup goes on after it was left: the first step that is still missing, or -1 when nothing is. */
export const goesOnAt = (steps: readonly string[], done: Record<string, boolean>): number => steps.findIndex((s) => (needed as readonly string[]).includes(s) && !done[s])

const starts: Record<string, true> = { model_key: true, discord: true, first_room: true }

/** Whether Home offers to go on with a setup that was left in the middle. */
export const setupLeft = (tutorial: { done?: boolean } | undefined, checklist: { id: string; done: boolean }[]): boolean => !tutorial?.done && checklist.some((c) => !c.done && starts[c.id])

export type TurnSeen = { id: string; outcome: string }
const failed = new Set(['error', 'limited', 'budget', 'paused', 'disabled'])

/** What the newest turns of a room say about a first call: the answer, a call that got none, or nothing yet. A
 * message that was not for the bot says nothing. */
export function firstCall(turns: TurnSeen[] | undefined): { state: 'waiting' | 'answered' | 'failed'; id: string } {
  for (const turn of turns ?? []) {
    if (turn.outcome === 'answered') return { state: 'answered', id: turn.id }
    if (failed.has(turn.outcome)) return { state: 'failed', id: turn.id }
  }
  return { state: 'waiting', id: '' }
}
