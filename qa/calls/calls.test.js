import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { test } from 'node:test'
import { data, launch, login, proveMedia, request, until } from './browser.js'

const dock = (page) => page.getByTestId('call-dock')
const callRow = (page, id) => page.locator(`[data-testid="call-history-row"][data-call-id="${id}"]`)
const callCard = (page, id) => page.getByTestId(`chat-call-card-${id}`)
const callInfo = async (user, id) => data(await request(user, `/api/v1/calls/${id}`), 'call status')

async function createChat(user, members, title) {
  const { page } = user
  await page.goto('/chats')
  await page.getByTestId(title ? 'new-group' : 'new-chat').click()
  if (title) await page.getByTestId('chat-title').fill(title)
  for (const member of members) await page.getByTestId(`chat-agent-${member.id}`).check()
  const [response] = await Promise.all([
    page.waitForResponse((response) =>
      new URL(response.url()).pathname === '/api/v1/chats' && response.request().method() === 'POST'),
    page.getByTestId('create-chat').click()
  ])
  const thread = await data(response, 'create chat')
  await page.waitForURL(`**/chats/${thread.id}`)
  return thread.id
}

async function openChat(page, id) {
  await page.goto('/chats')
  await page.getByTestId('chat-thread-' + id).click()
  await page.waitForURL(`**/chats/${id}`)
}

async function sendMessage(page, text) {
  const input = page.getByTestId('chat-message-input')
  await input.fill(text)
  await input.press('Enter')
  await page.getByTestId(/^chat-message-\d+$/).getByText(text, { exact: true }).waitFor()
}

async function connected(page) {
  await page.locator('[data-testid="call-dock"][data-state="connected"]').waitFor()
}

async function startCall(page, thread, mode) {
  await page.getByTestId('chat-call-' + mode).click()
  await page.getByTestId('call-prejoin').waitFor()
  const path = `/api/v1/chats/${thread}/calls`
  const [response] = await Promise.all([
    page.waitForResponse((response) =>
      new URL(response.url()).pathname === path && response.request().method() === 'POST'),
    page.getByTestId('call-join-confirm').click()
  ])
  const call = await data(response, 'start call')
  await connected(page)
  return call.id
}

async function joinCall(page, button) {
  await page.getByTestId(button).click()
  await page.getByTestId('call-prejoin').waitFor()
  await page.getByTestId('call-join-confirm').click()
  await connected(page)
}

async function waitActive(user, call, count) {
  await until(`Expected an active call with ${count} participants`, async () => {
    const state = await callInfo(user, call)
    return state.state === 'active' && state.count === count && state.connected_at
  })
}

async function waitEnded(user, call, people) {
  const state = await until('Call did not end', async () => {
    const current = await callInfo(user, call)
    return current.state === 'ended' && current
  })
  assert.ok(state.connected_at && state.ended_at, 'Both call duration timestamps must exist')
  assert.ok(Date.parse(state.connected_at) <= Date.parse(state.ended_at))
  assert.deepEqual(state.participants.map(({ id }) => id).sort(), people.map(({ id }) => id).sort())
}

async function deny(response, label) {
  assert.ok([403, 404].includes(response.status()), `${label}: expected denial, got ${response.status()}`)
  const body = await response.json()
  assert.ok(['not_allowed', 'not_found'].includes(body.message))
}

test('private chat and a two-person audio call', { timeout: 100000 }, async (t) => {
  const browser = await launch()
  t.after(() => browser.close())
  const [host, peer] = await Promise.all([login(browser, 1), login(browser, 2)])
  await peer.page.goto('/chats')
  const thread = await createChat(host, [peer])
  const message = 'Private QA ' + randomUUID()
  await sendMessage(host.page, message)
  await peer.page.getByTestId('chat-unread-' + thread).waitFor()
  await peer.page.getByTestId('chat-thread-' + thread).click()
  await peer.page.getByTestId(/^chat-message-\d+$/).getByText(message, { exact: true }).waitFor()
  await peer.page.getByTestId('chat-unread-' + thread).waitFor({ state: 'hidden' })

  const call = await startCall(host.page, thread, 'audio')
  await joinCall(peer.page, 'call-accept')
  await waitActive(host, call, 2)
  await proveMedia([host.page, peer.page], { video: false, name: 'direct-audio' })
  const microphone = host.page.getByTestId('call-microphone')
  const muted = peer.page.locator('[data-local="false"] [aria-label="Muted"]')
  await microphone.click()
  await muted.waitFor()
  await microphone.click()
  await muted.waitFor({ state: 'hidden' })
  await proveMedia([host.page, peer.page], { video: false, name: 'direct-unmuted' })

  await peer.page.getByTestId('call-leave').click()
  await Promise.all([host, peer].map(({ page }) => dock(page).waitFor({ state: 'hidden' })))
  await waitEnded(host, call, [host, peer])
  await callCard(host.page, call).getByText(/^Ended/).waitFor()
})

test('three-person video, late join, chat during the call, history and member scope', { timeout: 150000 }, async (t) => {
  const browser = await launch()
  t.after(() => browser.close())
  const [host, peer, outsider] = await Promise.all([login(browser, 1), login(browser, 2), login(browser, 4)])
  await outsider.page.goto('/calls')
  await until('Outside agent WebSocket did not connect', outsider.socketOpen)

  // The late joiner signs in after the call has already become active.
  const directory = await data(await request(host, '/api/v1/chats/agents'), 'chat directory')
  const lateAgent = directory.find(({ name }) => name === 'Call QA 03')
  assert.ok(lateAgent, 'Missing the third test agent. Apply seed.sql.')
  const title = 'Group QA ' + randomUUID().slice(0, 8)
  const thread = await createChat(host, [peer, lateAgent], title)

  await openChat(peer.page, thread)
  const call = await startCall(host.page, thread, 'video')
  await joinCall(peer.page, 'chat-active-call-join')
  await waitActive(host, call, 2)
  const late = await login(browser, 3)
  await openChat(late.page, thread)
  await joinCall(late.page, 'chat-active-call-join')
  await waitActive(host, call, 3)
  await proveMedia([host.page, peer.page, late.page], { video: true, name: 'group-video' })

  const otherPages = [peer.page, late.page]
  const camera = host.page.getByTestId('call-camera')
  await camera.click()
  for (const page of otherPages) {
    const hostTile = page.locator('[data-local="false"]').filter({ hasText: host.name })
    await hostTile.waitFor()
    await hostTile.locator('video').waitFor({ state: 'detached' })
  }
  await camera.click()
  const screen = host.page.getByTestId('call-screen-share')
  await screen.click()
  await proveMedia([host.page, ...otherPages], { video: true, sharing: true, name: 'group-screen' })
  for (const page of otherPages) {
    assert.ok(await page.getByTestId('call-screen-share').isDisabled())
  }
  await screen.click()
  for (const page of [host.page, ...otherPages]) {
    await page.getByTestId('call-focused').waitFor({ state: 'hidden' })
  }

  await host.page.getByTestId('call-compact').click()
  const message = 'Group QA during video ' + randomUUID()
  await sendMessage(host.page, message)

  // Calls and text share the app shell; a client-side navigation keeps the room.
  await host.page.getByTestId('nav-calls').filter({visible:true}).click()
  await host.page.waitForURL('**/calls')
  await connected(host.page)
  await callRow(host.page, call).getByTestId('call-history-context').click()
  await host.page.waitForURL(`**/chats/${thread}`)
  await connected(host.page)
  await host.page.getByTestId('call-compact').click()
  await proveMedia([host.page, peer.page, late.page], { video: true, name: 'group-after-navigation' })
  for (const { page } of [peer, late]) {
    const compact = dock(page).getByTestId('call-compact')
    await compact.click()
    await page.getByTestId(/^chat-message-\d+$/).getByText(message, { exact: true }).waitFor()
    await compact.click()
  }

  const outsidersThreads = await data(await request(outsider, '/api/v1/chats'), 'outside chat list')
  const outsidersCalls = await data(await request(outsider, '/api/v1/calls'), 'outside call list')
  assert.ok(!outsidersThreads.some(({ id }) => id === thread), 'Private group appeared in outside chat list')
  assert.ok(!outsidersCalls.some(({ id }) => id === call), 'Private call appeared in outside history')
  await deny(await request(outsider, `/api/v1/chats/${thread}/messages`), 'outside messages')
  await deny(await request(outsider, `/api/v1/calls/${call}`), 'outside call status')
  await deny(await request(outsider, `/api/v1/calls/${call}/join`, { session_id: randomUUID() }), 'outside join')
  await deny(await request(peer, `/api/v1/calls/${call}/end`, {}), 'non-host end')

  await late.page.getByTestId('call-leave').click()
  await dock(late.page).waitFor({ state: 'hidden' })
  await waitActive(host, call, 2)
  await proveMedia([host.page, peer.page], { video: true, name: 'group-after-leave' })
  await host.page.getByTestId('call-end').click()
  await host.page.getByTestId('call-end-confirm').click()
  await Promise.all([host, peer].map(({ page }) => dock(page).waitFor({ state: 'hidden' })))
  await waitEnded(host, call, [host, peer, late])
  await callCard(host.page, call).getByText(/^Ended/).waitFor()
  await host.page.getByTestId(/^chat-message-\d+$/).getByText(message, { exact: true }).waitFor()
  await host.page.getByTestId('nav-calls').filter({visible:true}).click()
  const row = callRow(host.page, call)
  await row.getByText(title, { exact: true }).waitFor()
  await row.getByText(/^Ended · \d+(?:m \d+)?s$/).waitFor()
  await row.getByText(/Call QA 03/).waitFor()
  assert.equal(await callRow(outsider.page, call).count(), 0)
  assert.equal(await outsider.page.getByTestId('call-incoming').count(), 0)
  assert.ok(outsider.socketOpen(), 'Outside agent must stay connected during the scope check')
  assert.ok(!outsider.events.some(({ data }) =>
    data?.thread_id === thread || data?.call_id === call), 'Outside agent received a private event')
})
