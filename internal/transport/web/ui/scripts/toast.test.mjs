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

test('a failure stays with the dialog that raised it, and never shows up in one opened later', async () => {
  const m = await loadLib('toast.svelte.ts', [['export const toasts = $state<Toast[]>([])', 'export const toasts: Toast[] = []'], ['export const openDialogs = $state<string[]>([])', 'export const openDialogs: string[] = []']])
  const shownIn = (id) => m.toasts.filter((t) => m.inDialog(t) && t.dialog === id).map((t) => t.title)
  const first = m.dialogOpened('first')
  m.toast('error', 'failed in the first')
  first()
  const other = m.dialogOpened('other')
  assert.deepEqual(shownIn('other'), [], 'an unrelated dialog')
  assert.deepEqual(m.toasts.filter(m.inDialog), [], 'it is in the page stack')
  other()
  m.dialogOpened('first')
  assert.deepEqual(shownIn('first'), [], 'the same dialog opened again')
  // one raised in a dialog on top of another moves down when the top one closes: the page behind is still inert
  const top = m.dialogOpened('confirm')
  m.toast('error', 'failed on top')
  assert.deepEqual(shownIn('confirm'), ['failed on top'])
  top()
  assert.deepEqual(shownIn('first'), ['failed on top'])
  assert.match(src('components/Dialog.svelte'), /x\.dialog === uid && inDialog\(x\)/)
})

const src = (p) => readFileSync(new URL(`../src/${p}`, import.meta.url), 'utf8')

test('messages are announced, and stay clear of the save bar', () => {
  const toaster = src('components/Toaster.svelte')
  assert.match(toaster, /role="alert"/)
  assert.match(toaster, /role="status"/)
  assert.match(toaster, /bottom:[^;]*var\(--savebar-h/)
  assert.match(src('components/Dialog.svelte'), /class="messages" role="alert"/)
  assert.match(src('components/SaveBar.svelte'), /barHeight\(bar\)/)
  // the bar sits above the phone's home indicator, so what it covers includes it, and the toasts count it once
  assert.match(src('lib/barheight.ts'), /setProperty\('--savebar-h',[^\n]*env\(safe-area-inset-bottom\)/)
  assert.match(toaster, /var\(--savebar-h, env\(safe-area-inset-bottom\)\)\);/)
  assert.match(src('styles/global.css'), /scroll-padding-bottom: var\(--savebar-h/)
})

test('Save and Undo give the focus back for the keyboard only, also when the bar is gone at once', () => {
  const bar = src('components/SaveBar.svelte')
  assert.match(bar, /byKeys = e\.detail === 0/, 'a mouse or a finger must not throw the page back to the edited field')
  assert.match(bar, /if \(!byKeys\) return/)
  // without the closing animation the bar is already unbound when the count drops: it cannot be asked then
  assert.doesNotMatch(bar, /count > 0 \|\| !bar/)
})

test('the bar of chosen rooms keeps messages off its buttons and hands the keyboard back to the list', () => {
  const rooms = src('pages/Rooms.svelte')
  assert.match(rooms, /barHeight\(bar\)/)
  assert.match(rooms, /noteBar\(e\.detail === 0\)/)
  assert.match(rooms, /input\[data-room="\$\{room\}"\]/)
})
