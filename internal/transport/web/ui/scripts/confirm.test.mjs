// Nothing is deleted, withdrawn or cancelled by one click: the button opens a confirmation, or the message offers an undo.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../src', import.meta.url))
const files = readdirSync(root, { recursive: true }).filter((f) => f.endsWith('.svelte')).map((f) => [f.replaceAll('\\', '/'), readFileSync(join(root, f), 'utf8')])

// a red button's handler: only what opens a dialog, or a function named here with its reason
const OPENS = /(Open = true|askFirst\(|askWithdraw\(|onremove\(|openReset|preview\b)/
const ALLOWED = {
  'components/TurnDetail.svelte': [/review\?\.ask/], // opens the review dialog
  'pages/Memory.svelte': [/review\?\.ask/],
  'components/connections/FallbackDialog.svelte': [/fbRows = /], // a row of a form that is not saved yet
  'pages/Block.svelte': [/^detach\(c\)$/, /^cancel$/], // undone from the message; the work done so far is kept
  'pages/Room.svelte': [/goneOpen = true\)\) : detach\(a\)/],
  'pages/People.svelte': [/^unblock\(id\)$/], // undone from the message
  'pages/Maintenance.svelte': [/^runReset$/, /^runRestore$/], // the buttons inside those dialogs
}

// every opening tag of a button component, read to its own ">" (attributes hold code with braces and arrows)
function* buttons(text) {
  for (const m of text.matchAll(/<(?:Button|IconButton)\b/g)) {
    let depth = 0
    let end = m.index
    while (text[end] !== '>' || depth) {
      if (text[end] === '{') depth++
      else if (text[end] === '}') depth--
      end++
    }
    yield text.slice(m.index, end + 1)
  }
}
const isRed = (tag) => /(variant|tone)="danger(-ghost)?"/.test(tag)
function handler(tag) {
  const at = tag.indexOf('onclick={')
  if (at < 0) return ''
  let depth = 0
  for (let i = at + 8; i < tag.length; i++) {
    if (tag[i] === '{') depth++
    else if (tag[i] === '}' && --depth === 0) return tag.slice(at + 9, i).replace(/^\(\) => /, '').trim()
  }
  return ''
}

test('every red button asks first or can be undone', () => {
  let seen = 0
  for (const [file, text] of files) {
    for (const tag of buttons(text)) {
      const run = isRed(tag) && handler(tag)
      if (!run) continue
      seen++
      assert.ok(OPENS.test(run) || (ALLOWED[file] ?? []).some((re) => re.test(run)), `${file}: ${run} runs at once`)
    }
  }
  assert.ok(seen >= 25, `only ${seen} red buttons were recognised`)
})
