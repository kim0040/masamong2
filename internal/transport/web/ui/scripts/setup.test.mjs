// What the first setup works out from the answers it gets.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { libURL, loadLib } from './lib-load.mjs'

const rooms = libURL('rooms.ts', [["import { finds } from './find'", 'const finds = () => true']])
const { roomChoices, stillBlocked, onlyConnecting, namesWith, goesOnAt, setupLeft, firstCall } = await loadLib('setup.ts', [["from './rooms'", `from "${rooms}"`]])

const words = { hidden: (tail) => `hidden ${tail}`, server: (tail) => `server ${tail}` }
const ch = (id, name, guild = 'g1', type = 'text') => ({ id, name, guild_id: guild, type })

test('only text channels the bot can see are offered; those it cannot see are counted', () => {
  const list = [ch('1', 'general'), ch('2', '___hidden___'), ch('3', 'Voice', 'g1', 'voice'), ch('4', 'news')]
  assert.deepEqual(roomChoices(list, { g1: 'Home' }, words), {
    choices: [{ value: '1', label: '#general', group: undefined }, { value: '4', label: '#news', group: undefined }],
    hidden: 1,
  })
})

test('with several servers every channel stands under its server', () => {
  const { choices } = roomChoices([ch('1', 'general'), ch('2', 'general', 'g2'), ch('3', 'chat', '900000123456')], { g1: 'Home', g2: 'Work' }, words)
  assert.deepEqual(choices.map((c) => c.group), ['Home', 'Work', 'server 123456'])
})

test('a saved room is blocked by what the person did not choose', () => {
  const gate = (key, blocks = true) => ({ key, blocks, route: '/' })
  const left = stillBlocked([gate('respond_command'), gate('respond_off'), gate('perms'), gate('mention', false)])
  assert.deepEqual(left.map((g) => g.key), ['perms'])
  assert.deepEqual(stillBlocked(undefined), [])
  assert.equal(onlyConnecting([]), false)
  assert.equal(onlyConnecting([gate('discord_down')]), true)
  assert.equal(onlyConnecting([gate('discord_down'), gate('perms')]), false)
})

test("the bot listens to the name it has on Discord, and a name of one's own stays first", () => {
  const defaults = ['마사몽', 'masamong']
  assert.deepEqual(namesWith(defaults, defaults, 'Momo'), ['Momo', '마사몽', 'masamong'])
  assert.deepEqual(namesWith(['Coco'], defaults, 'Momo'), ['Coco', 'Momo'])
  assert.deepEqual(namesWith(defaults, defaults, ' MASAMONG '), defaults, 'it listens to that name already')
  assert.deepEqual(namesWith(defaults, defaults, ''), defaults, 'the bot is not known yet')
  assert.equal(namesWith(['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'], defaults, 'Momo').length, 8)
})

test('a setup that was left goes on at the first step the bot cannot do without', () => {
  const steps = ['welcome', 'model', 'discord', 'room', 'test']
  assert.equal(goesOnAt(steps, { model: true, discord: false, room: true }), 2)
  assert.equal(goesOnAt(steps, { model: true, discord: true, room: true, test: false }), -1)
  const list = (done) => ['model_key', 'discord', 'first_room', 'backup'].map((id) => ({ id, done: done.includes(id) }))
  assert.equal(setupLeft({}, list(['model_key'])), true)
  assert.equal(setupLeft(undefined, list(['model_key', 'discord', 'first_room'])), false, 'a backup is not part of the setup')
  assert.equal(setupLeft({ done: true }, list([])), false, 'the person finished it')
})

test('the newest turn that says something about the call decides', () => {
  assert.deepEqual(firstCall([]), { state: 'waiting', id: '' })
  assert.deepEqual(firstCall([{ id: 'c', outcome: 'not_addressed' }, { id: 'b', outcome: 'error' }, { id: 'a', outcome: 'answered' }]), { state: 'failed', id: 'b' })
  assert.deepEqual(firstCall([{ id: 'b', outcome: 'answered' }, { id: 'a', outcome: 'error' }]), { state: 'answered', id: 'b' })
  assert.deepEqual(firstCall([{ id: 'a', outcome: 'silent' }]), { state: 'waiting', id: '' })
})
