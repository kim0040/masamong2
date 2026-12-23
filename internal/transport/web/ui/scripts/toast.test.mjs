// Where a message is shown: a failure raised behind a modal dialog cannot be heard or closed, so it goes into the
// dialog; the rest of the page's messages stay where they were.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { loadLib } from './lib-load.mjs'

globalThis.__state = (v) => v

test('failures and warnings raised while a dialog is open belong to it, and only while one is open', async () => {
  const m = await loadLib('toast.svelte.ts', [['export const toasts = $state<Toast[]>([])', 'export const toasts: Toast[] = []'], ['export const openDialogs = $state<string[]>([])', 'export const openDialogs: string[] = []']])
  m.toast('error', 'before')
  const close = m.dialogOpened('a')
  m.toast('error', 'failed inside')
  m.toast('warn', 'warned inside')
  m.toast('ok', 'saved', undefined, { label: 'go', run() {} })
  assert.deepEqual(m.toasts.filter(m.inDialog).map((t) => t.title), ['failed inside', 'warned inside'])
  close()
  assert.deepEqual(m.toasts.filter(m.inDialog), [], 'after closing, every message is back in the page stack')
})

const src = (p) => readFileSync(new URL(`../src/${p}`, import.meta.url), 'utf8')

test('messages are announced, and stay clear of the save bar', () => {
  const toaster = src('components/Toaster.svelte')
  assert.match(toaster, /role="alert"/)
  assert.match(toaster, /role="status"/)
  assert.match(toaster, /bottom:[^;]*var\(--savebar-h/)
  assert.match(src('components/Dialog.svelte'), /class="messages" role="alert"/)
  assert.match(src('components/SaveBar.svelte'), /setProperty\('--savebar-h'/)
  assert.match(src('styles/global.css'), /scroll-padding-bottom: var\(--savebar-h/)
})
