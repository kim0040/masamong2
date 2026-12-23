// Accessibility smoke checks over the page sources: mouse-only affordances must have a real,
// labeled control for keyboard and screen readers.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'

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

const file = (p) => readFileSync(new URL(`../src/${p}`, import.meta.url), 'utf8')

test('the main area carries the page name, and banners are not inside it', () => {
  const shell = file('components/Shell.svelte')
  assert.match(shell, /<main id="main"[^>]*aria-label=\{pageName\.value/)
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
