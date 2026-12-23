<script lang="ts">
  import type { Snippet } from 'svelte'
  import TopBar from './TopBar.svelte'
  import Sidebar from './Sidebar.svelte'
  import Palette from './Palette.svelte'
  import Banners from './Banners.svelte'
  import Tour from './Tour.svelte'
  import SectionTabs from './SectionTabs.svelte'
  import { t } from '../lib/i18n.svelte'
  import { pageName } from '../lib/title.svelte'

  let { children }: { children: Snippet } = $props()
  let paletteOpen = $state(false)
  let menuOpen = $state(false)

  function key(e: KeyboardEvent) {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault()
      paletteOpen = !paletteOpen
    } else if (e.key === '/' && !paletteOpen && !(e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement || e.target instanceof HTMLSelectElement)) {
      e.preventDefault()
      paletteOpen = true
    }
  }
</script>

<svelte:window onkeydown={key} />

<a class="skip-link" href="#main" data-native>{t('nav.skip')}</a>
<TopBar onsearch={() => (paletteOpen = true)} onmenu={() => (menuOpen = !menuOpen)} pinned={menuOpen || paletteOpen} {menuOpen} />
<div class="body">
  <Sidebar bind:mobileOpen={menuOpen} />
  <div class="col">
    <!-- outside main: a banner and its buttons are not part of the page that was opened -->
    <Banners />
    <main id="main" tabindex="-1" aria-label={(!pageName.moving && pageName.value) || undefined}>
      <div class="page"><SectionTabs />{@render children()}</div>
    </main>
  </div>
</div>
<Palette bind:open={paletteOpen} />
<Tour />

<style>
  .body {
    display: flex;
    min-height: calc(100dvh - var(--topbar-h));
  }
  .col {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-width: 0;
  }
  main {
    flex: 1;
    min-width: 0;
    outline: none;
    view-transition-name: page;
  }
  .page {
    padding: var(--s-6) clamp(16px, 2.2vw, 40px) calc(var(--s-10) + var(--savebar-h, 0px));
  }
</style>
