// Loads one console module (src/lib/*.ts) for a node --test file: the TypeScript is transpiled and the
// imports that need the browser or Svelte are swapped for small stand-ins, as the other tests here do.
//   const m = await loadLib('secret.ts', [["import { postJSON } from './api.svelte'", 'const postJSON = globalThis.__postJSON']])
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { compileModule } from 'svelte/compiler'
import ts from 'typescript'

const svelte = (path) => new URL(`../node_modules/svelte/src/${path}`, import.meta.url).href
/** Svelte as the browser gets it: Node would take the server's, where nothing is reactive. */
export const browserSvelte = svelte('index-client.js')

const asURL = (js) => `data:text/javascript,${encodeURIComponent(js)}#${Math.random()}`

/** A module with runes ($state, $effect), from its source, compiled for the browser. */
export const runesURL = (source) =>
  asURL(compileModule(source, { generate: 'client', filename: 'module.svelte.js' }).js.code
    .replaceAll(/from (['"])svelte\1/g, `from "${browserSvelte}"`)
    .replaceAll(/from (['"])svelte\/internal\/client\1/g, `from "${svelte('internal/client/index.js')}"`)
    .replaceAll(/import (['"])svelte\/internal\/[^'"]*\1;?/g, ''))

/** One module as a URL, for a test whose module imports it: ["from './rooms'", `from "${libURL('rooms.ts')}"`] (double quotes: the URL keeps the source's single ones). */
export const libURL = (file, replacements = []) => asURL(libJS(file, replacements))

/** The JavaScript of one module: libURL's, or for a module with runes what runesURL takes. */
export function libJS(file, replacements = []) {
  let source = readFileSync(new URL(`../src/lib/${file}`, import.meta.url), 'utf8')
  for (const [from, to] of replacements) {
    assert.ok(source.includes(from), `${file} no longer contains: ${from}`)
    source = source.replace(from, to)
  }
  return ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext } }).outputText
}

export const loadLib = (file, replacements = []) => import(libURL(file, replacements))
