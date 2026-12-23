<script lang="ts">
  import { untrack } from 'svelte'
  import { t } from '../lib/i18n.svelte'
  import { num } from '../lib/format'
  // Says how many results a filter left, for someone who cannot see the list change. Spoken after the person changes
  // a filter (filter: what they chose), never for a refresh that arrives by itself.
  let { filter, count, loading = false }: { filter: string; count: number; loading?: boolean } = $props()
  let said = $state('')
  let waiting = $state(false)
  const first = untrack(() => filter)
  let asked = first
  $effect(() => {
    if (filter === asked) return
    asked = filter
    said = ''
    waiting = true
  })
  // a short pause, so that typing in a search box speaks once
  $effect(() => {
    if (!waiting || loading) return
    const n = count
    const timer = setTimeout(() => {
      said = n ? t('result.shown', { n: num(n) }) : t('result.none')
      waiting = false
    }, 500)
    return () => clearTimeout(timer)
  })
</script>

<p class="sr-only" role="status">{said}</p>
