// One reason of channels.why ("Why no answer?") as a sentence. Missing Discord permissions are named, with the place in
// Discord where they are given: the console cannot change them.
import { t } from './i18n.svelte'

export type Gate = { key: string; blocks: boolean; args?: Record<string, any>; route: string }

export const gateText = (w: Gate): string =>
  w.args?.missing ? `${t(`why.${w.key}`, { missing: w.args.missing.map((p: string) => t(`perm.${p}`)).join(', ') })} ${t('room.perms_fix')}` : t(`why.${w.key}`, { ...w.args })
