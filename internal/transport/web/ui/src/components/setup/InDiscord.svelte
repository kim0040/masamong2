<script lang="ts">
  // The end of the setup: calling the bot in the room that was just saved. Its answer shows here by itself.
  import { onDestroy, untrack } from 'svelte'
  import { t } from '../../lib/i18n.svelte'
  import { call } from '../../lib/api.svelte'
  import { onLive } from '../../lib/live.svelte'
  import { latest } from '../../lib/seqload'
  import { firstCall } from '../../lib/setup'
  import Button from '../Button.svelte'
  import CopyButton from '../CopyButton.svelte'
  import Status from '../Status.svelte'
  import WhyNoAnswer from '../WhyNoAnswer.svelte'
  import * as I from '../../lib/icons'

  let { bot, guild, channel, room, answered = $bindable(false) }: { bot: { bot_id: string; bot_name: string } | null; guild: string; channel: string; room: string; answered?: boolean } = $props()
  const hello = $derived(t('setup.try.hello'))
  let seen = $state<ReturnType<typeof firstCall>>({ state: 'waiting', id: '' })
  let why = $state(false)
  const looks = latest()
  async function look() {
    const live = looks.start()
    const r = await call('turns.list', { guild_id: guild, channel_id: channel, limit: 5 })
    if (!live() || !r.ok) return
    seen = firstCall(r.output.turns)
    answered = seen.state === 'answered'
  }
  $effect(() => {
    void [guild, channel]
    untrack(() => void look())
  })
  onDestroy(onLive(['turn'], () => void look()))
  onDestroy(looks.cancel)
</script>

<ol class="how">
  <li>{t('setup.try.open', { room })} <a href="https://discord.com/channels/{guild}/{channel}" target="_blank" rel="noopener">{t('setup.try.open_go')}</a></li>
  <li>{t('setup.try.say')}
    <!-- a pasted "@name" is only text; the ID in this form is what Discord turns into a mention -->
    {#if bot}<span class="say"><code>@{bot.bot_name} {hello}</code><CopyButton text="<@{bot.bot_id}> {hello}" /></span>{/if}</li>
</ol>
<div class="seen" role="status">
  {#if seen.state === 'answered'}<Status tone="ok" label={t('setup.try.answered')} />
  {:else if seen.state === 'failed'}<Status tone="danger" label={t('setup.try.failed')} /><a class="small" href="/turns?id={seen.id}">{t('why.see')}</a>
  {:else}<Status tone="busy" label={t('setup.try.waiting')} />{/if}
  {#if seen.state !== 'answered'}<Button size="sm" variant="ghost" icon={I.CircleHelp} onclick={() => (why = true)}>{t('why.title')}</Button>{/if}
</div>
<WhyNoAnswer bind:open={why} {guild} {channel} />

<style>
  .say {
    display: inline-flex;
    align-items: center;
    gap: var(--s-1);
  }
  .seen {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--s-2) var(--s-3);
  }
</style>
