// One reason of channels.why ("Why no answer?") as a sentence, with the missing Discord permissions by name.
import { t } from './i18n.svelte'

export type Gate = { key: string; blocks: boolean; args?: Record<string, any>; route: string }

export const gateText = (w: Gate): string => t(`why.${w.key}`, w.args?.missing ? { missing: w.args.missing.map((p: string) => t(`perm.${p}`)).join(', ') } : { ...w.args })
