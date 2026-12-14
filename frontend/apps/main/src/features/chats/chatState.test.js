import assert from 'node:assert/strict'
import { test } from 'vitest'
import {
  buildTimeline,
  callDuration,
  directoryTeams,
  exceedsLimit,
  isLiveCall,
  mergeMessages,
  newClientID,
  readTarget,
  visibleThreadCalls
} from './chatState.js'

const timestamp = (second) =>
  `2026-12-14T12:00:${String(second).padStart(2, '0')}.000Z`
const message = (seq, second, text) => ({
  seq,
  created_at: timestamp(second),
  text
})
const call = (id, second, fields = {}) => ({
  id,
  created_at: timestamp(second),
  ...fields
})

test('merge reconciles send echoes, websocket repeats and older pages in sequence order', () => {
  const local = [message(2, 20, 'two'), message(4, 22, 'server acknowledgment')]
  const incoming = [
    message(1, 19, 'one'),
    message(2, 20, 'two'),
    message(3, 21, 'three'),
    message(4, 22, 'four')
  ]
  assert.deepEqual(mergeMessages(local, incoming), incoming)
  assert.deepEqual(mergeMessages(incoming, []), incoming)
})

test('timeline interleaves calls, deduplicates call IDs and preserves server message order', () => {
  const messages = [message(1, 8), message(2, 32), message(3, 27)]
  const calls = [
    call('new', 20, { state: 'active' }),
    call('new', 20, { state: 'ringing' }),
    call('old', 4, { state: 'ended' })
  ]
  const currentPage = buildTimeline(messages, calls, true)
  assert.deepEqual(
    currentPage.map(({ key }) => key),
    ['message-1', 'call-new', 'message-2', 'message-3']
  )
  assert.equal(currentPage[1].call.state, 'active')
  assert.equal(buildTimeline(messages, calls, false)[0].key, 'call-old')
})

test('read target only advances to fetched messages when viewing the end of the chat', () => {
  assert.equal(readTarget(42, 3, true, true), 42)
  assert.equal(readTarget(42, 3, false, true), 0)
  assert.equal(readTarget(42, 3, true, false), 0)
  assert.equal(readTarget(42, 0, true, true), 0)
})

test('team selection uses only the agents returned in the available directory', () => {
  const output = directoryTeams([
    { id: 8, teams: [{ id: 10, name: 'Support' }] },
    {
      id: 12,
      teams: [
        { id: 2, name: 'Accounts' },
        { id: 10, name: 'Support' }
      ]
    },
    { id: 13 }
  ])
  assert.deepEqual(output, [
    { id: 2, name: 'Accounts', memberIDs: [12] },
    { id: 10, name: 'Support', memberIDs: [8, 12] }
  ])
})

test('duration starts from connection and only open calls can be joined', () => {
  assert.equal(
    callDuration({ connected_at: timestamp(3), ended_at: timestamp(17) }),
    '14s'
  )
  assert.equal(callDuration({ ended_at: timestamp(17) }), '')
  assert.equal(
    callDuration({ connected_at: timestamp(20), ended_at: timestamp(17) }),
    ''
  )
  assert.equal(isLiveCall({ state: 'ringing' }), true)
  assert.equal(isLiveCall({ state: 'active' }), true)
  assert.equal(isLiveCall({ state: 'ended' }), false)
})

test('message retry identifiers are valid version 4 UUIDs', () => {
  const uuid = newClientID()
  assert.match(
    uuid,
    /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
  )
  assert.notEqual(newClientID(), uuid)
})

test('limits count Unicode code points and ignore trimmed whitespace', () => {
  assert.equal(exceedsLimit(' 🙂🙂 ', 2), false)
  assert.equal(exceedsLimit('🙂🙂🙂', 2), true)
})

test('current membership sees an earlier live call but only terminal calls from its own period', () => {
  const rows = [
    call('old-ended', 1, { thread_id: 'group', state: 'ended' }),
    call('other', 20, { thread_id: 'different-group', state: 'active' }),
    call('old-active', 2, { thread_id: 'group', state: 'active' }),
    call('new-ended', 13, { thread_id: 'group', state: 'ended' })
  ]
  const thread = { id: 'group', membership_joined_at: timestamp(9) }
  assert.deepEqual(
    visibleThreadCalls(rows, thread).map(({ id }) => id),
    ['old-active', 'new-ended']
  )
})
