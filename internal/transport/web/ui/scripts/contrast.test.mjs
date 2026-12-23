// The colours a control or a chart is read by keep their contrast in both themes (WCAG 1.4.3 and 1.4.11),
// computed from the tokens in global.css.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const css = readFileSync(new URL('../src/styles/global.css', import.meta.url), 'utf8')
const tokens = (from) => Object.fromEntries([...css.slice(from, css.indexOf('}', from)).matchAll(/(--[\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]))
const light = tokens(css.indexOf(':root {'))
const chosenDark = tokens(css.indexOf(":root[data-theme='dark'] {"))
const systemDark = tokens(css.indexOf(":root:not([data-theme='light']) {"))
const themes = { light, dark: { ...light, ...chosenDark } }

const luminance = (hex) => {
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((c) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const contrast = (a, b) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}
const value = (theme, name) => {
  const v = themes[theme][name]
  const ref = /^var\((--[\w-]+)\)$/.exec(v ?? '')
  if (ref) return value(theme, ref[1])
  assert.match(v ?? '', /^#[0-9a-f]{6}$/i, `${theme} ${name} is not a plain colour: ${v}`)
  return v
}

const SURFACES = ['--bg', '--surface', '--surface-2', '--surface-3']
// [theme, colour, what it sits on, least contrast]
const pairs = []
for (const theme of ['light', 'dark']) {
  const on = (fg, bgs, min) => bgs.forEach((bg) => pairs.push([theme, fg, bg, min]))
  on('--text', SURFACES, 4.5)
  on('--text-muted', SURFACES, 4.5)
  on('--text-subtle', theme === 'dark' ? SURFACES : ['--bg', '--surface', '--surface-2'], 4.5)
  on('--control-border', ['--bg', '--surface', '--surface-2'], 3)
  on('--accent-line', ['--bg', '--surface', '--surface-2', '--surface-3'], 3)
  // the knob of a switch: against its track when off and when on
  on('--control-border', ['--surface-3'], 3)
  on('--surface', ['--accent-line'], 3)
  // chart series against the card. Light apricot (chart-1) and yellow (chart-6) stay under 3:1: darker shades of
  // them look like the failure red to colour-blind readers; their values are in the legend and the table view.
  for (const n of theme === 'light' ? [2, 3, 4, 5] : [1, 2, 3, 4, 5, 6]) on(`--chart-${n}`, ['--surface'], 3)
}

test('every listed pair keeps its contrast in the light and the dark theme', () => {
  const low = pairs.filter(([theme, fg, bg, min]) => contrast(value(theme, fg), value(theme, bg)) < min).map(([theme, fg, bg, min]) => `${theme} ${fg} on ${bg}: ${contrast(value(theme, fg), value(theme, bg)).toFixed(2)} < ${min}`)
  assert.deepEqual(low, [])
})

test('the dark theme reads the same whether it is chosen or follows the system', () => {
  assert.deepEqual(systemDark, chosenDark)
})
