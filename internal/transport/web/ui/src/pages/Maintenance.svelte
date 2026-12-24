<script lang="ts">
  import { untrack } from 'svelte'
  import { t } from '../lib/i18n.svelte'
  import { scrollable } from '../lib/scrollable'
  import { tp, joinPath } from '../lib/platform'
  import { call, session, can, practice } from '../lib/api.svelte'
  import { resource } from '../lib/resource.svelte'
  import { toast } from '../lib/toast.svelte'
  import { num, bytes, datetime, relative, duration } from '../lib/format'
  import { overview, startOverview } from '../lib/overview.svelte'
  import { noteLifecycle } from '../lib/live.svelte'
  import { useConfig, patchConfig } from '../lib/config.svelte'
  import { parseRetentionDays } from '../lib/validate'
  import { backupKinds, holds, noRoom, otherFiles, type DiskUse } from '../lib/diskuse'
  import PageHeader from '../components/PageHeader.svelte'
  import Card from '../components/Card.svelte'
  import Button from '../components/Button.svelte'
  import Status from '../components/Status.svelte'
  import KeyValue from '../components/KeyValue.svelte'
  import Segmented from '../components/Segmented.svelte'
  import Select from '../components/Select.svelte'
  import Switch from '../components/Switch.svelte'
  import Field from '../components/Field.svelte'
  import Input from '../components/Input.svelte'
  import CopyButton from '../components/CopyButton.svelte'
  import Confirm from '../components/Confirm.svelte'
  import Dialog from '../components/Dialog.svelte'
  import EmptyState from '../components/EmptyState.svelte'
  import LoadState from '../components/LoadState.svelte'
  import Skeleton from '../components/Skeleton.svelte'
  import * as I from '../lib/icons'

  startOverview()
  const cfg = useConfig()
  const storage = resource<any>('storage.status', () => ({ counts: false }), { live: ['config', 'audit'] })
  const disk = $derived<DiskUse | undefined>(storage.data?.disk)
  // counting rows reads every table, so it waits until somebody opens the list
  const rows = $state<{ tables: Record<string, number> | null; error: string }>({ tables: null, error: '' })
  async function countRows() {
    const r = await call('storage.status')
    if (r.ok) rows.tables = r.output.tables ?? {}
    rows.error = r.ok ? '' : (r.error?.message ?? '')
  }
  // making or checking a backup can take many minutes: the poll keeps "started … ago" right between events
  const backups = resource<any>('backup.list', () => ({}), { live: ['audit'], poll: 15_000 })
  const autostart = practice.on ? undefined : resource<any>('runtime.autostart', () => ({})) // the practice service never starts by itself
  // registered with systemd: a server without a desktop, so there is no tray icon either
  const onServer = $derived(autostart?.data?.autostart?.method === 'systemd')
  const updates = resource<any>('updates.status', () => ({}), { live: ['config'] })
  // what changed in the running version, for operators and for chat members (updates.notes); "earlier" steps back one version
  let newsVersion = $state('')
  const news = resource<any>('updates.notes', () => (newsVersion ? { version: newsVersion } : {}))
  let checkingUpdate = $state(false)
  async function checkUpdate() {
    checkingUpdate = true
    const r = await call('updates.check')
    checkingUpdate = false
    if (!r.ok) toast('error', t('common.failed'), r.error?.message)
    else void updates.refresh()
  }
  // the latest release, in words
  const updateLine = $derived.by(() => {
    const u = updates.data
    if (!u) return '–'
    if (u.dev_build) return t('maint.update.dev')
    if (!u.check) return t('maint.update.off')
    const st = u.state ?? {}
    if (!st.checked_at) return t('maint.update.never')
    if (st.status === 'unavailable') return t('maint.update.unavailable')
    if (st.status === 'error') return t('maint.update.error')
    return u.newer ? t('maint.update.newer', { v: st.latest }) : t('maint.update.current')
  })
  // after a restart that changes what the console should show (a new version, a reset), load the page
  // again once the service answers in its new state
  function reloadWhen(ready: (h: any) => boolean, to: string) {
    noteLifecycle('restart')
    const until = Date.now() + 120000
    const tick = async () => {
      try {
        const r = await fetch('/api/health', { cache: 'no-store' })
        if (r.ok && ready(await r.json())) return void location.assign(to)
      } catch {
        // still restarting
      }
      if (Date.now() < until) setTimeout(tick, 1500)
    }
    setTimeout(tick, 1500)
  }
  let installOpen = $state(false)
  async function installUpdate() {
    const from = updates.data?.current
    const r = await call('updates.apply', { confirm: updates.data?.state?.latest })
    if (!r.ok) return void toast('error', t('common.failed'), r.error?.message)
    toast('ok', r.output?.message ?? '', t('maint.update.restarting'))
    reloadWhen((h) => !!h.version && h.version !== from, location.pathname)
  }
  // a recent update this console installed, shown once the new version runs
  const justUpdated = $derived.by(() => {
    const a = updates.data?.last_applied
    return a && a.to === updates.data?.current && Date.now() - Date.parse(a.at) < 3 * 864e5 ? a : null
  })
  let resetOpen = $state(false)
  let resetBackup = $state(true)
  let resetKeys = $state(false)
  let resetTyped = $state('')
  let resetting = $state(false)
  function openReset() {
    resetBackup = true
    resetKeys = false
    resetTyped = ''
    resetOpen = true
  }
  async function runReset() {
    resetting = true
    const r = await call('instance.reset', { confirm: 'reset', backup: resetBackup, delete_keys: resetKeys })
    resetting = false
    if (!r.ok) return void toast('error', t('common.failed'), r.error?.message)
    resetOpen = false
    toast('ok', r.output?.message ?? '', t('maint.reset.restarting'))
    reloadWhen((h) => h.ready === false, '/')
  }
  let backingUp = $state(false)
  async function backup() {
    backingUp = true
    const r = await call('backup.create')
    r.ok ? toast('ok', t('maint.backup_done'), r.output.name) : toast('error', t('maint.backup_failed'), r.error?.message)
    await backups.refresh() // the button is busy until then: the old list still says a backup is being made, which disables it
    backingUp = false
  }
  // The service checks, not this request: reading the whole copy can take many minutes, and leaving the page
  // must not end it. The list shows how it went; a toast says so to whoever asked and is still here.
  const asked = new Map<string, string>() // backup name → when the check asked for here started
  async function verify(name: string) {
    const r = await call('backup.verify', { name, wait: false })
    if (r.ok) asked.set(name, r.output.started_at)
    else toast('error', r.error?.code === 'BACKUP_VERIFY_FAILED' ? t('maint.verify_fail', { name }) : t('common.failed'), r.error?.message)
    void backups.refresh()
  }
  $effect(() => {
    const list = backups.data?.backups ?? []
    untrack(() => {
      for (const { name, check } of list) {
        const from = asked.get(name)
        if (!from || !check || check.state === 'checking' || check.at < from) continue
        asked.delete(name)
        check.state === 'ok' ? toast('ok', t('maint.verify_ok', { name })) : toast('error', t('maint.verify_fail', { name }))
      }
    })
  })
  const checkTone = { checking: 'busy', ok: 'ok', failed: 'danger' } as const
  const making = $derived(backups.data?.running)
  const checking = $derived((backups.data?.backups ?? []).some((b: any) => b.check?.state === 'checking'))
  const upgradeFailed = $derived(backups.data?.upgrade_state && !backups.data.upgrade_state.ok ? backups.data.upgrade_state : null)

  // schedule (config backup.*)
  const pol = $derived(cfg.doc?.backup ?? { schedule: 'weekly', hour: 4, weekday: 0, keep: 4 })
  async function setPolicy(key: string, value: unknown) {
    await patchConfig([{ path: ['backup', key], value }], { success: t('maint.schedule_saved') })
    void backups.refresh()
  }
  const hours = Array.from({ length: 24 }, (_, h) => ({ value: String(h), label: `${String(h).padStart(2, '0')}:00` }))
  const weekdays = Array.from({ length: 7 }, (_, d) => ({ value: String(d), label: t(`weekday.${d}`) }))
  let keepDraft = $state('')
  $effect(() => {
    keepDraft = String(pol.keep ?? 4)
  })

  // the daily release check (config updates.check): unset = on
  const updateCheckOn = $derived(cfg.doc?.updates?.check !== false)
  async function setUpdateCheck(v: boolean) {
    await patchConfig([v ? { path: ['updates', 'check'], op: 'unset' } : { path: ['updates', 'check'], value: false }], { success: t('maint.update.saved') })
    void updates.refresh()
  }

  // retention.*: days each kind of operational record is kept; empty = the default at the right, -1 = forever.
  // pending and context follow usage and turn_detail while unset, as they did before they had keys of their own.
  const RETENTION = ['turn_days', 'turn_detail_days', 'trace_days', 'audit_days', 'usage_days', 'query_cache_days', 'image_days', 'ledger_days', 'pending_days', 'context_days'] as const
  const ret = $derived(cfg.doc?.retention ?? {})
  const retDefOf = (k: (typeof RETENTION)[number]): number => {
    if (k === 'pending_days') return ret.usage_days || 14
    if (k === 'context_days') return ret.turn_detail_days || 30
    return { turn_days: 400, turn_detail_days: 30, trace_days: 30, audit_days: 400, usage_days: 14, query_cache_days: 7, image_days: 14, ledger_days: 90 }[k] ?? 0
  }
  let retErr = $state<Record<string, string>>({})
  async function setRetention(k: (typeof RETENTION)[number], raw: string) {
    const path = ['retention', k]
    const parsed = parseRetentionDays(raw)
    if (parsed.kind === 'invalid') {
      retErr = { ...retErr, [k]: t('maint.retention.invalid') }
      return
    }
    retErr = { ...retErr, [k]: '' }
    if (parsed.kind === 'unset') {
      if (ret[k] == null) return
      return patchConfig([{ path, op: 'unset' }], { success: t('maint.retention.saved') })
    }
    await patchConfig([{ path, value: parsed.days }], { success: t('maint.retention.saved') })
  }

  // restore: preview → type the name → staged → restart
  let restoreFor = $state<any>(null)
  let restoreOpen = $state(false)
  let preview = $state<any>(null)
  let previewErr = $state('')
  let restoreTyped = $state('') // the backup's name, typed in the same dialog as the preview
  let restoring = $state(false)
  async function openRestore(b: any) {
    restoreFor = b
    preview = null
    previewErr = ''
    restoreTyped = ''
    restoreOpen = true
    const r = await call('backup.restoreDryRun', { name: b.name })
    if (restoreFor?.name !== b.name) return // another backup was opened while this one was checked
    if (r.ok) preview = r.output
    else previewErr = r.error?.message ?? ''
  }
  async function runRestore() {
    restoring = true
    const r = await call('backup.restore', { name: restoreFor.name, confirm: restoreFor.name })
    restoring = false
    restoreOpen = false
    // a damaged database cannot be copied: the answer says where its files are kept instead
    if (r.ok) toast('info', t('maint.restore_started'), r.output.kept ? r.output.message : t('maint.restore_started_body', { safety: r.output.safety_backup }))
    else toast('error', t('maint.restore_failed'), r.error?.message)
    void backups.refresh()
  }
  // the previous bot's personal feature settings (migration.apply): plan first, then bring over
  let v1Path = $state('')
  let v1Plan = $state<any>(null)
  let v1Err = $state('')
  let v1Busy = $state(false)
  let v1Open = $state(false)
  async function v1(confirm: boolean) {
    v1Busy = true
    v1Err = ''
    const r = await call('migration.apply', { path: v1Path.trim(), ...(confirm ? { confirm: true } : {}) })
    v1Busy = false
    if (r.ok) {
      v1Plan = r.output.plan
      if (confirm) toast('ok', t('maint.v1_done'))
    } else {
      v1Plan = null
      v1Err = r.error?.message ?? ''
    }
  }
  const v1Total = $derived(v1Plan ? v1Plan.consents + v1Plan.fortune_profiles + v1Plan.school_notice_profiles + v1Plan.transfer_subscriptions : 0)
  let delFor = $state('')
  let delOpen = $state(false)
  async function del() {
    const r = await call('backup.delete', { name: delFor })
    r.ok ? toast('ok', t('maint.deleted', { name: delFor })) : toast('error', t('common.failed'), r.error?.message)
    void backups.refresh()
  }

  // start at login
  let autoBusy = $state(false)
  async function setAutostart(on: boolean) {
    autoBusy = true
    const r = await call('runtime.autostart.set', { enabled: on })
    autoBusy = false
    if (r.ok) toast('ok', on ? t('maint.autostart_on') : t('maint.autostart_off'))
    else toast('error', t('common.failed'), r.error?.message)
    void autostart?.refresh()
  }

  let restartOpen = $state(false)
  let stopOpen = $state(false)
  async function restart() {
    const r = await call('runtime.restart')
    if (r.ok) noteLifecycle('restart')
    else toast('error', t('common.failed'), r.error?.message)
  }
  async function stop() {
    const r = await call('runtime.stop')
    if (r.ok) noteLifecycle('stop')
    else toast('error', t('common.failed'), r.error?.message)
  }
  const kindTone = (k: string) => (k === 'auto' ? 'info' : k === 'prerestore' || k === 'prereset' ? 'warn' : 'neutral') as 'info' | 'warn' | 'neutral'
  const last = $derived(backups.data?.last_restore)
</script>

<PageHeader title={t('maint.title')} description={t('maint.desc')} />

{#if practice.on}
  <div class="callout practice mb"><span class="ic"><I.FlaskConical size={16} /></span><span>{t('practice.maint_note')}</span></div>
{/if}
{#if last}
  <div class="callout {last.ok ? 'ok' : 'danger'} mb enter">
    <span class="ic">{#if last.ok}<I.CircleCheck size={16} />{:else}<I.CircleAlert size={16} />{/if}</span>
    <span class="break">{last.ok ? t('maint.last_restore_ok', { name: last.name, when: relative(last.at) }) : last.safety_backup ? t('maint.last_restore_fail', { name: last.name, error: last.error ?? '', safety: last.safety_backup }) : `${t('maint.restore_failed')}: ${last.error ?? ''}`}{#if last.kept}{' '}{t('maint.last_restore_kept', { folder: last.kept })}{/if}</span>
  </div>
{/if}
{#if backups.data?.restore_pending}
  <div class="callout warn mb"><span class="ic"><I.RotateCcw size={16} /></span><span>{t('maint.restore_pending')}</span></div>
{/if}

<div class="cols">
  <Card class="a-service" title={t('maint.service')} description={t('maint.service_desc')}>
    <div class="stack">
      <KeyValue items={[
        { k: t('maint.instance'), v: session.value?.instance },
        { k: t('maint.version'), v: session.value?.version },
        { k: t('maint.update.label'), v: updateLine },
        { k: t('maint.uptime'), v: overview.data ? duration(overview.data.uptime_sec) : '–' },
        { k: t('maint.data_root'), v: session.value?.data_root, mono: true },
        { k: t('conn.bind'), v: session.value?.bind, mono: true },
      ]} />
      <div class="row">
        <Button icon={I.RotateCcw} disabled={!can('runtime.restart') || practice.on} onclick={() => (restartOpen = true)}>{t('maint.restart')}</Button>
        <Button variant="danger-ghost" icon={I.Power} disabled={!can('runtime.stop') || practice.on} onclick={() => (stopOpen = true)}>{t('maint.stop')}</Button>
        <Button href="/lite" data-native variant="ghost" icon={I.ExternalLink}>{t('nav.lite')}</Button>
      </div>
      {#if justUpdated}
        <div class="callout ok"><span class="ic"><I.CircleCheck size={16} /></span><span class="break">{t('maint.update.done', { to: justUpdated.to, backup: justUpdated.backup })}</span></div>
      {/if}
      {#if updates.data?.newer}
        <div class="callout update"><span class="ic"><I.Sparkles size={16} /></span>
          <div class="stack tight">
            <span><strong>{t('maint.update.newer', { v: updates.data.state.latest })}</strong>{#if updates.data.state?.url} · <a href={updates.data.state.url} target="_blank" rel="noopener noreferrer">{t('maint.update.notes')}</a>{/if}</span>
            {#if updates.data.latest_notes}
              {@const ln = updates.data.latest_notes}
              <div class="stack tight">
                {#each [['operator', ln.operator], ['user', ln.user]] as [who, items]}
                  {#if (items ?? []).length}
                    <span class="xs muted">{t(`maint.news.${who}`)}</span>
                    <ul class="news-list">{#each items as it}<li class="small break">{it}</li>{/each}</ul>
                  {/if}
                {/each}
              </div>
            {/if}
            {#if updates.data.can_apply}
              <div class="row"><Button size="sm" variant="primary" icon={I.Download} disabled={!can('updates.apply') || practice.on} onclick={() => (installOpen = true)}>{t('maint.update.install')}</Button></div>
            {:else}
              <span class="small">{updates.data.apply_blocked && updates.data.apply_blocked !== 'practice' ? tp(`maint.update.blocked.${updates.data.apply_blocked}`) : t('maint.update.how', { v: updates.data.state.latest })}</span>
            {/if}
          </div>
        </div>
      {/if}
      {#if updates.data && !updates.data.dev_build && updates.data.check}
        <div class="row"><Button size="sm" variant="ghost" icon={I.RefreshCw} loading={checkingUpdate} disabled={!can('updates.check') || practice.on} onclick={checkUpdate}>{t('maint.update.check')}</Button>
          {#if updates.data.state?.checked_at}<span class="xs muted">{t('maint.update.checked', { when: relative(updates.data.state.checked_at) })}</span>{/if}</div>
      {/if}
      {#if cfg.loaded}<Switch checked={updateCheckOn} disabled={!can('config.patch')} onchange={setUpdateCheck} label={t('maint.update.check_daily')} hint={t('maint.update.check_daily_hint')} />{/if}
      <p class="xs muted">{t('maint.cli_only.drain')}</p>
    </div>
  </Card>

  <Card class="a-news" title={t('maint.news.title')} description={news.data?.found ? t('maint.news.version', { v: news.data.version, date: news.data.date }) : t('maint.news.desc')}>
    {#if news.data?.found}
      <div class="stack">
        {#each [['operator', news.data.operator], ['user', news.data.user]] as [who, items]}
          {#if (items ?? []).length}
            <section class="news-sec">
              <h3 class="small h">{t(`maint.news.${who}`)}</h3>
              <ul class="news-list">{#each items as it}<li class="small break">{it}</li>{/each}</ul>
            </section>
          {/if}
        {/each}
        <div class="row">
          {#if news.data.previous}<Button size="sm" variant="ghost" icon={I.History} onclick={() => (newsVersion = news.data.previous)}>{t('maint.news.earlier', { v: news.data.previous })}</Button>{/if}
          {#if newsVersion}<Button size="sm" variant="ghost" onclick={() => (newsVersion = '')}>{t('maint.news.current')}</Button>{/if}
        </div>
      </div>
    {:else if news.data}
      <p class="small muted">{t('maint.news.none')}</p>
    {/if}
  </Card>

  <Card class="a-autostart" title={t('maint.autostart')} description={onServer ? t('maint.autostart_desc_server') : t('maint.autostart_desc', { tray: tp('platform.tray') })}>
    {#if practice.on}
      <p class="small muted">{t('maint.practice_real_only')}</p>
    {:else if autostart?.data?.autostart}
      {@const a = autostart.data.autostart}
      <div class="stack">
        <Switch checked={a.enabled} disabled={autoBusy || !can('runtime.autostart.set')} label={t('maint.autostart_switch')} hint={t(`maint.autostart_method.${a.method}`)} onchange={setAutostart} />
        {#if a.note}<p class="xs warn-t break">{a.note}</p>{/if}
        {#if a.enabled && a.linger === 'off'}<div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('maint.autostart_linger')} <code>loginctl enable-linger</code></span></div>
        {:else if a.enabled && a.linger === 'unknown'}<div class="callout"><span class="ic"><I.Info size={16} /></span><span>{t('maint.autostart_linger_unknown')} <code>loginctl show-user --property=Linger $USER</code></span></div>{/if}
        <details><summary class="small muted">{t('maint.autostart_detail')}</summary>
          <KeyValue items={[{ k: t('maint.autostart_where'), v: a.path, mono: true }, { k: t('maint.autostart_cmd'), v: (a.command ?? []).join(' '), mono: true }]} />
        </details>
        {#if !onServer}<div class="callout"><span class="ic"><I.Info size={16} /></span><span>{t('maint.tray_note', { tray: tp('platform.tray') })}</span></div>{/if}
      </div>
    {:else if autostart?.error}
      <p class="small err">{autostart.error.message}</p>
    {/if}
  </Card>

  <Card class="a-storage" title={t('maint.storage')} description={t('maint.storage_desc')}>
    {#if storage.data}
      <div class="stack">
        <div class="row"><Status tone="ok" label="SQLite" />{#if storage.data.restart_pending}<Status tone="warn" label={t('maint.restart_pending')} />{/if}</div>
        {#if disk}
          {@const size = bytes((disk.database_bytes ?? 0) + (disk.wal_bytes ?? 0))}
          {#if noRoom(disk)}<div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('attention.backup_no_room', { free: bytes(disk.backup_free_bytes ?? disk.free_bytes), need: bytes(disk.next_backup_bytes) })}</span></div>{/if}
          <KeyValue items={[
            { k: t('maint.location'), v: storage.data.location, mono: true },
            { k: t('maint.b.backend'), v: (disk.reusable_bytes ?? 0) >= 1 << 20 ? t('maint.disk.db', { size, reuse: bytes(disk.reusable_bytes) }) : size },
            { k: t('maint.backups'), v: disk.backups.count ? t('maint.disk.backups', { n: disk.backups.count, size: bytes(disk.backups.bytes) }) : '–' },
            { k: t('maint.disk.files'), v: otherFiles(disk).map((f) => `${t(`maint.disk.f.${f.key}`)} ${bytes(f.bytes)}`).join(' · ') },
            { k: t('maint.disk.free'), v: disk.backup_free_bytes === undefined ? bytes(disk.free_bytes) : t('maint.disk.free_two', { free: bytes(disk.free_bytes), backup: bytes(disk.backup_free_bytes) }) },
            { k: t('maint.disk.next'), v: disk.next_backup_bytes === undefined ? '–' : t('maint.disk.about', { size: bytes(disk.next_backup_bytes) }) },
          ]} />
          {#if (disk.reusable_bytes ?? 0) >= 1 << 20}<p class="xs muted">{t('maint.disk.reuse_note')}</p>{/if}
        {/if}
        <details ontoggle={(e) => { if (e.currentTarget.open) void countRows() }}><summary class="small muted">{t('maint.holds')}</summary>
          {#if rows.tables}
            <KeyValue items={holds(rows.tables).map((h) => ({ k: t(`maint.holds.${h.key}`), v: num(h.n) }))} />
            <details><summary class="small muted">{t('maint.tables')}</summary>
              <div use:scrollable class="table-scroll"><table class="table"><tbody>{#each Object.entries(rows.tables).sort((a, b) => b[1] - a[1]) as [k, n] (k)}<tr><td class="mono small">{k}</td><td class="r num">{num(n)}</td></tr>{/each}</tbody></table></div>
            </details>
          {:else if rows.error}<p class="small err">{rows.error}</p>
          {:else}<Skeleton lines={3} />{/if}
        </details>
        <p class="xs muted">{t('maint.cli_only.migrate')}</p>
      </div>
    {/if}
  </Card>

  <Card class="a-retention" title={t('maint.retention.title')} description={t('maint.retention.desc')}>
    {#if cfg.loaded}
      <div class="stack">
        <div class="ret-grid">
          {#each RETENTION as k (k)}
            <div class="ret">
              <label class="small" for="ret-{k}">{t(`maint.retention.k.${k}`)}</label>
              <div class="row"><Input id="ret-{k}" type="number" min="-1" inputmode="numeric" value={ret[k] ?? ''} invalid={!!retErr[k]} aria-describedby={retErr[k] ? `ret-${k}-err` : undefined} placeholder={retDefOf(k) < 0 ? '-1' : String(retDefOf(k))} onchange={(e) => setRetention(k, e.currentTarget.value)} /><span class="xs muted nowrap">{retDefOf(k) < 0 ? t('maint.retention.forever') : t('maint.retention.def', { n: retDefOf(k) })}</span></div>
              {#if retErr[k]}<p class="xs err" id="ret-{k}-err">{retErr[k]}</p>{/if}
            </div>
          {/each}
        </div>
        <p class="xs muted">{t('maint.retention.note')}</p>
      </div>
    {/if}
  </Card>

  <Card class="a-v1" title={t('maint.v1_title')} description={t('maint.v1_desc')}>
    <div class="stack">
      <form class="row" onsubmit={(e) => { e.preventDefault(); if (v1Path.trim()) void v1(false) }}>
        <div class="grow"><Input bind:value={v1Path} mono placeholder={t('maint.v1_path_ph')} aria-label={t('maint.v1_path')} oninput={() => (v1Plan = null)} /></div>
        <Button type="submit" loading={v1Busy && !v1Open} disabled={!v1Path.trim()}>{t('maint.v1_preview')}</Button>
      </form>
      {#if v1Err}<p class="small err break">{v1Err}</p>{/if}
      {#if v1Plan}
        <KeyValue items={[
          { k: t('maint.v1_consents'), v: num(v1Plan.consents) },
          { k: t('maint.v1_fortune'), v: num(v1Plan.fortune_profiles) },
          { k: t('maint.v1_school'), v: num(v1Plan.school_notice_profiles) },
          { k: t('maint.v1_transfer'), v: num(v1Plan.transfer_subscriptions) },
        ]} />
        {#if Object.keys(v1Plan.skipped ?? {}).length}
          <details><summary class="small muted">{t('maint.v1_skipped', { n: num(Object.values<number>(v1Plan.skipped).reduce((a, b) => a + b, 0)) })}</summary>
            <ul class="skips">{#each Object.entries<number>(v1Plan.skipped) as [k, n]}<li class="small"><span>{t(`maint.v1_skip.${k}`)}</span><span class="num muted">{num(n)}</span></li>{/each}</ul>
          </details>
        {/if}
        {#if v1Plan.applied}<Status tone="ok" label={t('maint.v1_applied')} />
        {:else}<div class="row"><Button variant="primary" icon={I.FolderInput} disabled={!v1Total} onclick={() => (v1Open = true)}>{t('maint.v1_apply', { n: num(v1Total) })}</Button></div>{/if}
      {/if}
      <p class="xs muted">{t('maint.v1_note')}</p>
    </div>
  </Card>

  <Card class="a-schedule" title={t('maint.schedule')} description={t('maint.schedule_desc')} data-tour="maint-schedule">
    <div class="stack">
      <Segmented label={t('maint.schedule')} value={pol.schedule} onchange={(v) => setPolicy('schedule', v)} options={[{ value: 'off', label: t('maint.sched.off') }, { value: 'daily', label: t('maint.sched.daily') }, { value: 'weekly', label: t('maint.sched.weekly') }]} />
      {#if pol.schedule !== 'off'}
        <div class="grid3">
          {#if pol.schedule === 'weekly'}
            <Field id="bk-wd" label={t('maint.weekday')}>{#snippet children({ id })}<Select {id} value={String(pol.weekday)} options={weekdays} onchange={(e) => setPolicy('weekday', Number((e.currentTarget as HTMLSelectElement).value))} />{/snippet}</Field>
          {/if}
          <Field id="bk-h" label={t('maint.hour')}>{#snippet children({ id })}<Select {id} value={String(pol.hour)} options={hours} onchange={(e) => setPolicy('hour', Number((e.currentTarget as HTMLSelectElement).value))} />{/snippet}</Field>
          <Field id="bk-k" label={t('maint.keep')} hint={t('maint.keep_hint')}>{#snippet children({ id, describedby })}<Input {id} type="number" min="1" max="100" inputmode="numeric" bind:value={keepDraft} aria-describedby={describedby} onchange={() => { const n = Number(keepDraft); if (n >= 1 && n <= 100 && n !== pol.keep) void setPolicy('keep', n) }} />{/snippet}</Field>
        </div>
      {/if}
      <KeyValue items={[
        { k: t('maint.next_backup'), v: backups.data?.next_backup_at ? `${datetime(backups.data.next_backup_at)} (${relative(backups.data.next_backup_at)})` : '–' },
        { k: t('maint.last_backup'), v: backups.data?.last_backup_at ? relative(backups.data.last_backup_at) : t('maint.never') },
        { k: t('maint.last_auto'), v: backups.data?.schedule_state?.last_run ? `${relative(backups.data.schedule_state.last_run)} · ${backups.data.schedule_state.ok ? t('common.ok') : t('common.failed')}` : '–' },
      ]} />
      {#if backups.data?.schedule_state && !backups.data.schedule_state.ok && backups.data.schedule_state.error}<p class="small err break">{backups.data.schedule_state.error}</p>{/if}
    </div>
  </Card>
</div>

<Card padded={false} title={t('maint.backups')} description={t('maint.backups_desc')} class="bk" data-tour="maint-backups">
  {#snippet actions()}<Button variant="primary" icon={I.Save} loading={backingUp} disabled={!can('backup.create') || (!!making && !backingUp)} aria-describedby={making ? 'bk-run' : undefined} onclick={backup}>{t('maint.backup_now')}</Button>{/snippet}
  {#if upgradeFailed}
    <div class="in"><div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span class="break">{t('attention.upgrade_backup_failed', { version: upgradeFailed.detail?.version, error: upgradeFailed.error })}</span></div></div>
  {/if}
  {#if making}
    <div class="in row" id="bk-run"><span role="status"><Status tone="busy" label={t(`maint.run.${making.phase}`)} /></span><span class="small">{t('maint.run.line', { kind: t(`maint.kind.${making.kind}`), when: relative(making.started_at) })}</span></div>
  {/if}
  {#if !backups.data}
    <div class="in"><LoadState res={backups}><Skeleton lines={3} /></LoadState></div>
  {:else if backups.data.backups.length === 0}
    {#if !making}<EmptyState compact pose="box" title={t('maint.no_backups')} description={t('maint.no_backups_body')} />{/if}
  {:else}
    <div use:scrollable class="table-scroll"><table class="table">
      <thead><tr><th>{t('maint.b.name')}</th><th>{t('maint.b.kind')}</th><th>{t('maint.b.created')}</th><th>{t('maint.b.backend')}</th><th class="r">{t('maint.size')}</th><th><span class="sr-only">{t('common.actions')}</span></th></tr></thead>
      <tbody>
        {#each backups.data.backups as b (b.name)}
          {@const folder = joinPath(backups.data.dir, b.name)}
          <tr><td class="bk-name"><div class="folder"><code class="mono break"><span class="xs muted break">{folder.slice(0, -b.name.length)}</span>{b.name}</code><CopyButton text={folder} label={t('maint.copy_folder', { name: b.name })} /></div>{#if b.check}<div class="check"><Status tone={checkTone[b.check.state as keyof typeof checkTone]} label={t(`maint.check.${b.check.state}`, { when: relative(b.check.at) })} size="sm" /></div>{/if}</td><td><Status tone={kindTone(b.kind)} label={t(`maint.kind.${b.kind}`)} size="sm" /></td>
            <td class="muted" title={datetime(b.created_at, true)}>{relative(b.created_at)}</td><td>{b.backend}</td><td class="r num">{bytes(b.size_bytes)}</td>
            <td class="r nowrap">
              <Button size="sm" variant="ghost" icon={I.ShieldCheck} loading={b.check?.state === 'checking'} onclick={() => verify(b.name)}>{t('maint.verify')}</Button>
              <Button size="sm" variant="ghost" icon={I.History} disabled={!can('backup.restore') || practice.on} onclick={() => openRestore(b)}>{t('maint.restore')}</Button>
              <Button size="sm" variant="danger-ghost" icon={I.Trash2} aria-label={t('maint.delete_named', { name: b.name })} disabled={!can('backup.delete')} onclick={() => { delFor = b.name; delOpen = true }}></Button>
            </td></tr>
        {/each}
      </tbody>
    </table></div>
  {/if}
  {#if checking}<p class="small muted in">{t('maint.check.note')}</p>{/if}
  {#if disk && backupKinds(disk).length > 1}<p class="small muted in">{backupKinds(disk).map((k) => t('maint.disk.kind', { kind: t(`maint.kind.${k.kind}`), n: k.count, size: bytes(k.bytes) })).join(' · ')}</p>{/if}
  <p class="xs muted foot">{t('maint.backup_note2')}</p>
</Card>

<Card title={t('maint.reset.title')} description={t('maint.reset.desc')} class="reset">
  <div class="row">
    <p class="small muted reset-text">{t('maint.reset.body')}</p>
    <Button variant="danger-ghost" icon={I.RotateCcw} disabled={!can('instance.reset') || practice.on} onclick={openReset}>{t('maint.reset.open')}</Button>
  </div>
</Card>

<Dialog bind:open={resetOpen} title={t('maint.reset.dialog_title')} size="sm">
  <div class="stack">
    <div class="callout danger"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('maint.reset.warn')}</span></div>
    <ul class="small reset-list">
      <li>{t('maint.reset.gone')}</li>
      <li class="muted">{t('maint.reset.kept')}</li>
    </ul>
    <Switch bind:checked={resetBackup} label={t('maint.reset.backup')} hint={t('maint.reset.backup_hint')} />
    {#if !resetBackup}<p class="xs err" role="alert">{t('maint.reset.no_backup')}</p>{/if}
    <Switch bind:checked={resetKeys} label={t('maint.reset.keys')} hint={t('maint.reset.keys_hint')} />
    <Field id="reset-word" label={t('common.type_to_confirm', { word: t('maint.reset.word') })}>{#snippet children({ id })}<Input {id} bind:value={resetTyped} autocomplete="off" spellcheck={false} />{/snippet}</Field>
  </div>
  {#snippet footer()}
    <Button variant="ghost" onclick={() => (resetOpen = false)}>{t('common.cancel')}</Button>
    <Button variant="danger" icon={I.RotateCcw} loading={resetting} disabled={resetTyped.trim().toLowerCase() !== t('maint.reset.word').toLowerCase()} onclick={runReset}>{t('maint.reset.confirm')}</Button>
  {/snippet}
</Dialog>
<Confirm bind:open={installOpen} title={t('maint.update.install_title', { v: updates.data?.state?.latest ?? '' })} body={t('maint.update.install_body')} confirmLabel={t('maint.update.install_confirm')} onconfirm={installUpdate} />

<Dialog bind:open={restoreOpen} title={t('maint.restore_title', { name: restoreFor?.name ?? '' })} description={t('maint.restore_desc')} size="lg">
  <div class="stack">
    {#if previewErr}
      <div class="callout danger" role="alert"><span class="ic"><I.CircleAlert size={16} /></span><span class="break">{previewErr}</span></div>
    {:else if !preview}
      <p class="small muted" role="status">{t('maint.restore_checking')}</p>
    {:else}
      <div class="callout ok"><span class="ic"><I.ShieldCheck size={16} /></span><span>{t('maint.restore_verified')}</span></div>
      <KeyValue items={[
        { k: t('maint.b.created'), v: datetime(preview.manifest?.created_at, true) },
        { k: t('maint.restore_rev'), v: t('maint.restore_rev_v', { from: preview.current_revision, to: preview.backup_revision }) },
        { k: t('maint.restore_method'), v: t(`maint.method.${preview.method}`) },
        { k: t('maint.b.backend'), v: preview.manifest?.backend },
        { k: t('maint.version'), v: preview.manifest?.version },
      ]} />
      <ol class="steps small">
        <li>{t('maint.restore_step1')}</li><li>{t('maint.restore_step2')}</li><li>{t('maint.restore_step3')}</li>
      </ol>
      <div class="callout warn"><span class="ic"><I.TriangleAlert size={16} /></span><span>{t('maint.restore_warn')}</span></div>
      <Field id="restore-name" label={t('common.type_to_confirm', { word: restoreFor?.name ?? '' })}>
        {#snippet children({ id })}
          <div class="row"><div style:flex="1"><Input {id} bind:value={restoreTyped} autocomplete="off" spellcheck={false} mono /></div><CopyButton text={restoreFor?.name ?? ''} /></div>
        {/snippet}
      </Field>
    {/if}
  </div>
  {#snippet footer()}
    <Button variant="ghost" onclick={() => (restoreOpen = false)}>{t('common.cancel')}</Button>
    <Button variant="danger" icon={I.History} disabled={!preview || restoreTyped.trim() !== restoreFor?.name} loading={restoring} onclick={runRestore}>{t('maint.restore_run')}</Button>
  {/snippet}
</Dialog>
<Confirm bind:open={v1Open} title={t('maint.v1_confirm_title')} body={t('maint.v1_confirm_body')} confirmLabel={t('maint.v1_apply', { n: num(v1Total) })} onconfirm={() => v1(true)} />
<Confirm bind:open={delOpen} danger title={t('maint.delete_title')} body={t('maint.delete_body', { name: delFor })} confirmLabel={t('common.delete')} onconfirm={del} />

<Confirm bind:open={restartOpen} title={t('maint.restart_title')} body={t('maint.restart_body')} confirmLabel={t('maint.restart_confirm')} onconfirm={restart} />
<Confirm bind:open={stopOpen} danger title={t('maint.stop_title')} body={t('maint.stop_body', { tray: tp('platform.tray') })} confirmLabel={t('maint.stop_confirm')} onconfirm={stop} />

<style>
  .cols {
    display: grid;
    gap: var(--s-4);
    grid-template-columns: minmax(0, 1fr);
    margin-bottom: var(--s-4);
  }
  /* pairs of similar height share a row; the short import form takes a row of its own */
  @media (min-width: 1000px) {
    .cols {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      grid-template-areas: 'service autostart' 'news news' 'storage schedule' 'retention retention' 'v1 v1';
    }
    .cols > :global(.a-service) { grid-area: service; }
    .cols > :global(.a-autostart) { grid-area: autostart; }
    .cols > :global(.a-news) { grid-area: news; }
    .cols > :global(.a-storage) { grid-area: storage; }
    .cols > :global(.a-schedule) { grid-area: schedule; }
    .cols > :global(.a-retention) { grid-area: retention; }
    .cols > :global(.a-v1) { grid-area: v1; }
  }
  .ret-grid {
    display: grid;
    gap: var(--s-3);
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr));
  }
  .ret {
    display: grid;
    gap: 4px;
  }
  .mb {
    margin-bottom: var(--s-4);
  }
  .grid3 {
    display: grid;
    gap: var(--s-3);
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 130px), 1fr));
  }
  .steps {
    margin: 0;
    padding-inline-start: 1.2em;
    display: grid;
    gap: 4px;
    color: var(--text-muted);
  }
  .foot,
  .in {
    padding: var(--s-3) var(--pad-card);
  }
  .bk-name {
    padding-block: var(--s-2);
  }
  /* the whole path, with the part that tells the backups apart on a line of its own. It may break anywhere, so without
     a width of its own the column would shrink to one letter a line where the table does not fit */
  .folder {
    display: flex;
    align-items: end;
    gap: var(--s-1);
    min-width: 160px;
  }
  .folder .xs {
    display: block;
  }
  @media (max-width: 640px) {
    .folder {
      min-width: 240px; /* the table scrolls sideways here in any case: shorter rows */
    }
  }
  .check {
    margin-top: 4px;
  }
  .err {
    color: var(--danger);
  }
  .warn-t {
    color: var(--warn);
  }
  .grow {
    flex: 1;
    min-width: 0;
  }
  .skips {
    list-style: none;
    margin: 8px 0 0;
    padding: 0;
    display: grid;
    gap: 4px;
  }
  .skips li {
    display: flex;
    justify-content: space-between;
    gap: var(--s-3);
  }
  .news-list {
    margin: 0;
    padding-inline-start: 1.2em;
    display: grid;
    gap: 4px;
  }
  .news-sec {
    display: grid;
    gap: var(--s-2);
  }
  .news-sec .h {
    margin: 0;
    font-weight: 600;
  }
  .callout.update {
    background: var(--accent-soft);
  }
  .callout.update .ic {
    color: var(--accent-text);
  }
  .tight {
    gap: var(--s-2);
  }
  /* the last thing on the page, apart from everything else */
  :global(.card.reset) {
    margin-top: var(--s-8);
    box-shadow: var(--shadow-border), inset 3px 0 0 var(--danger);
  }
  .reset-list {
    margin: 0;
    padding-inline-start: 1.2em;
    display: grid;
    gap: 6px;
  }
  .reset-text {
    flex: 1 1 260px;
    margin: 0;
  }
</style>
