import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import ts from 'typescript'

// The API client's logic without a browser: only Svelte's state rune and fetch are replaced.
const source = readFileSync(new URL('../src/lib/api.svelte.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.ESNext } }).outputText

async function load() {
  globalThis.$state = (value) => value
  globalThis.document = { documentElement: { setAttribute() {} } }
  globalThis.sessionStorage = { getItem: () => null }
  return import(`data:text/javascript,${encodeURIComponent(js)}#${Math.random()}`)
}

test('postJSON never throws: a network failure and a non-JSON reply both come back as an error result', async () => {
  const originalFetch = globalThis.fetch
  try {
    const api = await load()
    api.setErrorHints((code) => (code === 'OFFLINE' ? 'cannot reach the service' : ''))

    globalThis.fetch = async () => { throw new TypeError('Failed to fetch') }
    const offline = await api.postJSON('/api/secret', { value: 'x' })
    assert.equal(offline.status, 0)
    assert.equal(offline.body.ok, false)
    assert.equal(offline.body.error.code, 'OFFLINE')
    assert.equal(offline.body.error.message, 'cannot reach the service')
    assert.equal(api.session.offline, true)

    globalThis.fetch = async () => ({ status: 502, json: async () => { throw new SyntaxError('Unexpected token <') } })
    const html = await api.postJSON('/api/secret', { value: 'x' })
    assert.equal(html.status, 502)
    assert.deepEqual(html.body, { ok: false, error: { code: 'UNKNOWN', message: 'HTTP 502' } })

    globalThis.fetch = async () => ({ status: 200, json: async () => ({ ok: true, output: { stored_in: 'file' } }) })
    const ok = await api.postJSON('/api/secret', { value: 'x' })
    assert.equal(ok.status, 200)
    assert.equal(ok.body.output.stored_in, 'file')
    assert.equal(api.session.offline, false)
  } finally {
    globalThis.fetch = originalFetch
  }
})

// The general sentence of a code stood in front of every reason: "The data could not be read or written …
// (This system does not use systemd …)". A failure that the server names is said in its own words.
test('a failure with a name shows its own sentence, one without shows the sentence of its code', async () => {
  const originalFetch = globalThis.fetch
  try {
    const api = await load()
    const hints = { IO: 'could not read or write', INVALID_INPUT: 'check the input', PROVIDER_REJECTED: 'the service refused', TOOL_LIMITED: 'raise the limit', CONFIG_CONFLICT: 'reload and save again', BUDGET_EXCEEDED: 'change the budget', generic: 'Something went wrong.' }
    api.setErrorHints((code) => hints[code] ?? '')
    const says = async (error) => {
      globalThis.fetch = async () => ({ status: 200, json: async () => ({ ok: false, error }) })
      return (await api.call('x')).error.message
    }
    assert.equal(await says({ code: 'IO', message_key: 'autostart.no_systemd', message: 'no systemd here' }), 'no systemd here')
    assert.equal(await says({ code: 'INVALID_INPUT', message_key: 'memory.failed', message: 'the memory job did not end' }), 'the memory job did not end')
    // without a name, and with the name that stands for "a technical detail follows"
    assert.equal(await says({ code: 'INVALID_INPUT', message: 'query required' }), 'check the input (query required)')
    assert.equal(await says({ code: 'INVALID_INPUT', message_key: 'generic.error', message: 'query required' }), 'check the input (query required)')
    assert.equal(await says({ code: 'JOB_X', message_key: 'generic.error', message: 'job x' }), 'job x')
    // a service that failed: "something went wrong" adds nothing, its status does
    assert.equal(await says({ code: 'PROVIDER_REJECTED', message_key: 'generic.error', message: 'Something went wrong.', args: { provider: 'exa', status: 401 } }), 'the service refused (HTTP 401)')
    assert.equal(await says({ code: 'PROVIDER_REJECTED', message_key: 'generic.error', message: 'Something went wrong.', args: { provider: 'exa', status: 0 } }), 'the service refused')
    assert.equal(await says({ code: 'INVALID_INPUT', message_key: 'generic.error', message: 'Something went wrong.' }), 'check the input')
    assert.equal(await says({ code: 'IO', message_key: 'generic.error', message: 'the paid request was already sent', args: { provider: 'exa' } }), 'could not read or write (the paid request was already sent)')
    // sentences for the chat or the terminal, where the console names the menu
    assert.equal(await says({ code: 'CONFIG_CONFLICT', message_key: 'config.conflict', message: 'review the revision' }), 'reload and save again')
    assert.equal(await says({ code: 'BUDGET_EXCEEDED', message_key: 'summary.budget', message: 'the budget is used up' }), 'change the budget')
    assert.equal(await says({ code: 'BUDGET_EXCEEDED', message_key: 'people_backfill.over_budget', message: 'over the cap of this run' }), 'over the cap of this run')
    assert.equal(await says({ code: 'TOOL_LIMITED', message_key: 'tool.limited', message: 'weather: 3 of 3 today' }), 'raise the limit (weather: 3 of 3 today)')
  } finally {
    globalThis.fetch = originalFetch
  }
})
