// Accessibility smoke checks over the page sources: mouse-only affordances must have a real,
// labeled control for keyboard and screen readers.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { loadLib } from './lib-load.mjs'

const pages = new URL('../src/pages/', import.meta.url)

test('a clickable table row carries a nested, labeled button doing the same thing', () => {
  for (const file of readdirSync(pages).filter((f) => f.endsWith('.svelte'))) {
    const src = readFileSync(new URL(file, pages), 'utf8')
    // Each <tr ... onclick ...> up to its </tr>: pointer users get the row; everyone else needs the button.
    for (const m of src.matchAll(/<tr\b[^>]*onclick[^>]*>([\s\S]*?)<\/tr>/g)) {
      const body = m[1]
      const btn = body.match(/<button\b[^>]*>([\s\S]*?)<\/button>/)
      assert.ok(btn, `${file}: clickable <tr> has no nested button for keyboard users`)
      // The button needs an accessible name: an aria-label or inner content (text or Svelte
      // expressions like {u.name}) a screen reader can speak.
      const named = /aria-label=/.test(btn[0]) || /[{][\s\S]*[}]|[^<>{}\s]/.test(btn[1])
      assert.ok(named, `${file}: the row's button has no accessible name`)
    }
  }
})

test('elements with onclick that are not buttons use a role or live inside a component', () => {
  // A div/span/tr with onclick is an a11y smell unless a nested control covers it (checked above for tr).
  // Guard the pattern from spreading silently: list the elements each page puts onclick on.
  const offenders = []
  for (const file of readdirSync(pages).filter((f) => f.endsWith('.svelte'))) {
    const src = readFileSync(new URL(file, pages), 'utf8')
    for (const m of src.matchAll(/<(div|span|td|li)\b[^>]*\bonclick\b/g)) offenders.push(`${file}: <${m[1]} onclick>`)
  }
  assert.deepEqual(offenders, [], 'onclick belongs on buttons/links, not plain elements')
})

test('icon-only controls are not left unlabeled', () => {
  for (const file of readdirSync(pages).filter((f) => f.endsWith('.svelte'))) {
    const src = readFileSync(new URL(file, pages), 'utf8')
    // <Button icon={...} ...></Button> with no children text needs an aria-label or title.
    for (const m of src.matchAll(/<Button\b[^>]*icon=\{[^}]*\}[^>]*>([\s\S]*?)<\/Button>/g)) {
      if (m[1].trim()) continue // has visible text
      assert.ok(/aria-label=|title=/.test(m[0]), `${file}: icon-only <Button> without a label: ${m[0].slice(0, 120)}`)
    }
  }
})

test('a copy button in a table row says which row it copies from', () => {
  for (const file of readdirSync(pages).filter((f) => f.endsWith('.svelte'))) {
    const src = readFileSync(new URL(file, pages), 'utf8')
    for (const row of src.matchAll(/<tr\b[^>]*>([\s\S]*?)<\/tr>/g)) {
      for (const m of row[1].matchAll(/<CopyButton\b[^>]*>/g)) assert.ok(/label=\{t\([^)]*\{ name/.test(m[0]), `${file}: every row's button is called the same: ${m[0]}`)
    }
  }
})

test('every backup shows its folder, and the button copies exactly what is shown', () => {
  const src = readFileSync(new URL('Maintenance.svelte', pages), 'utf8')
  const list = src.match(/\{#each backups\.data\.backups as b[\s\S]*?\{\/each\}/)[0]
  const copied = list.match(/<CopyButton text=\{(\w+)\}/)?.[1]
  assert.ok(copied, 'a row has no copy button')
  assert.match(list, new RegExp(`\\{@const ${copied} = joinPath\\(backups\\.data\\.dir, b\\.name\\)\\}`))
  assert.match(list, new RegExp(`<code[^>]*><span[^>]*>\\{${copied}\\.slice\\(0, -b\\.name\\.length\\)\\}</span>\\{b\\.name\\}</code>`))
})

const file = (p) => readFileSync(new URL(`../src/${p}`, import.meta.url), 'utf8')

test('the main area carries the page name, and banners are not inside it', () => {
  const shell = file('components/Shell.svelte')
  assert.match(shell, /<main id="main"[^>]*aria-label=\{\(!pageName\.moving && pageName\.value\)/)
  assert.doesNotMatch(shell.slice(shell.indexOf('<main'), shell.indexOf('</main>')), /<Banners/)
})

test('a filtered list says how many results are left', () => {
  for (const page of ['Turns', 'Tools', 'Rooms']) assert.match(file(`pages/${page}.svelte`), /<ResultCount /, page)
})

test('a refused submit moves to the wrong box, and required boxes say so', () => {
  for (const f of ['pages/ToolNew', 'pages/Rooms', 'pages/Persona', 'pages/Block', 'pages/Tool', 'pages/Usage', 'pages/Setup', 'components/ImportWizard', 'components/LimitDialog', 'components/connections/KeyDialog', 'components/connections/PriceDialog'])
    assert.match(file(`${f}.svelte`), /focusFirstInvalid\(\)/, f)
  for (const f of ['pages/ToolNew', 'pages/Rooms', 'pages/Persona', 'components/ImportWizard', 'components/ToolInputs']) assert.match(file(`${f}.svelte`), /aria-required=\{required\}/, f)
  assert.match(file('components/SchemaField.svelte'), /\.inp\[aria-invalid='true'\]/)
})

test('a popover is a named dialog that closes when the focus leaves it', () => {
  const src = file('components/Popover.svelte')
  assert.match(src, /onfocusout=\{focusout\}/)
  assert.match(src, /role="dialog" aria-label=\{label\}/)
  for (const f of ['components/TopBar', 'pages/Blocks', 'pages/Room']) for (const m of file(`${f}.svelte`).matchAll(/<Popover\b[^>]*/g)) assert.match(m[0], /label=/, f)
})

test('Home draws its cards in the saved order, so Tab order follows the screen', () => {
  const home = file('pages/Home.svelte')
  assert.match(home, /\{#each shown as id \(id\)\}/)
  assert.doesNotMatch(home, /order: var\(--o-|row dense/)
})

test('the timeline’s bar style does not reach the legend swatch of the same name', () => {
  // a bare .up also matched .lg.up and positioned the swatch outside the legend
  assert.doesNotMatch(file('pages/Logs.svelte'), /^\s*\.up \{/m)
})

test('the heat map says its values: a table view, a readout line and a summary in its label', () => {
  const heat = file('components/Heatmap.svelte')
  assert.match(heat, /aria-pressed=\{asTable\}/)
  assert.match(heat, /<th scope="col"/)
  assert.match(heat, /<th scope="row"/)
  assert.match(heat, /aria-label="\{label\}\. \{summary\}"/)
  assert.match(heat, /class="readout/)
})

test('the room page keeps its tab in the address and its raw IDs behind a disclosure', () => {
  const room = file('pages/Room.svelte')
  assert.match(room, /setQuery\(\{ tab: cur \}\)/)
  assert.match(room, /<details class="ids">/)
  assert.doesNotMatch(room, /<code class="xs subtle">\{g\} \/ \{c\}<\/code>/)
})

test('after a move the main area is focused under the new page’s name, never the old one', async (tc) => {
  tc.mock.timers.enable({ apis: ['setTimeout'] })
  const heard = []
  let focused = false
  globalThis.__state = (v) => v
  globalThis.__tick = () => Promise.resolve()
  const cleanups = []
  globalThis.__effect = (fn) => cleanups.push(fn())
  const m = await loadLib('title.svelte.ts', [
    ["import { tick, untrack } from 'svelte'", 'const tick = globalThis.__tick, untrack = (f) => f(), $state = globalThis.__state, $effect = globalThis.__effect'],
    ["import { t } from './i18n.svelte'", 'const t = () => "app"'],
  ])
  const main = { blur: () => (focused = false), focus: () => { if (!focused) heard.push(m.pageName.moving ? undefined : m.pageName.value); focused = true } }
  globalThis.document = { getElementById: () => main, title: '' }
  const settle = async () => { for (let i = 0; i < 5; i++) await Promise.resolve() }
  const open = (name) => { const at = cleanups.length; m.useTitle(() => name); return () => cleanups.splice(at, 2).forEach((c) => c?.()) }

  const closeHome = open('Home')
  m.focusPage()
  main.focus() // the closing menu or dialog gives it back while the old page is still there
  focused = true
  tc.mock.timers.tick(5000) // the page's code is slow
  await settle()
  assert.deepEqual(heard, [undefined], 'the old name is not said, and the wait does not end on the old page')
  closeHome()
  const closeTools = open('Tools')
  await settle()
  assert.deepEqual(heard, [undefined, 'Tools'])

  // a page that names nothing still gets the focus
  focused = false
  m.focusPage()
  closeTools()
  tc.mock.timers.tick(1000)
  await settle()
  assert.equal(heard.length, 3)
  delete globalThis.document
})

test('Back and Forward name the page like a link does, and the menu leaves the focus to that', () => {
  const router = file('lib/router.svelte.ts')
  assert.equal(router.match(/traverse\((url|new URL)/g).length, 4, 'the definition and the three ways back')
  assert.match(router, /if \(moved\) focusPage\(\)/)
  assert.doesNotMatch(file('components/Sidebar.svelte'), /main\?\.focus\(/)
})

test('a failure inside a dialog is announced where it shows', () => {
  for (const [f, shown] of [['pages/Rooms', /role="alert">.*\{addErr\}/], ['pages/Persona', /role="alert">\{tryOut\.error\}/], ['pages/Persona', /role="alert">.*\{editErr\}/], ['pages/Settings', /role="alert">.*\{snapDiff\.error\}/], ['pages/Settings', /role="alert">.*\{changesOut\.error\}/], ['pages/Maintenance', /role="alert">.*\{previewErr\}/], ['components/connections/ModelPicker', /role="alert">.*conn\.catalog_error_recovery/], ['components/connections/WidthDialog', /role="alert">.*conn\.width_read_failed_body/]])
    assert.match(file(`${f}.svelte`).replace(/\n\s*</g, '<'), shown, f)
  // the server's and the list's failures are not a box's error text, which nothing announces
  assert.doesNotMatch(file('pages/Persona.svelte'), /return \(editErr =/)
})

test('only the page that is open is the current one in the menu', async () => {
  const m = await loadLib('nav.ts', [["import * as I from './icons'", 'const I = {}']])
  for (const path of ['/display', '/login', '/nope']) assert.equal(m.activeFor(path), '', path)
  assert.equal(m.activeFor('/'), '/')
  assert.equal(m.activeFor('/rooms/1/2'), '/rooms')
  assert.equal(m.activeFor('/usage'), '/stats')
})

test('an empty required box of a tool’s test form is marked and focused, and the setup marks only the wrong ID', () => {
  const tool = file('pages/Tool.svelte')
  assert.match(tool, /testMissing = missing\s*\n.*\n\s*return void focusFirstInvalid\(\)/)
  assert.match(file('components/ToolInputs.svelte'), /<Input \{id\} invalid=\{bad\}/)
  const setup = file('pages/Setup.svelte')
  assert.match(setup, /<main [^>]*id="main"[^>]*aria-label=/)
  assert.match(setup, /invalid=\{badID\.channel && !!idErr\}/)
  assert.doesNotMatch(setup, /invalid=\{!!idErr\}/)
})

test('a popover that would run off a narrow window is moved inside it', () => {
  const src = file('components/Popover.svelte')
  assert.match(src, /Math\.max\(12, Math\.min\(left, document\.documentElement\.clientWidth - 12 - panel\.offsetWidth\)\)/)
  assert.match(src, /new ResizeObserver\(keepInside\)/)
})
