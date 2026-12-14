import assert from 'node:assert/strict'
import { test } from 'node:test'
import { baseURL, data, launch, login, newBrowser, proveMedia, request, until } from './browser.js'

const ticket = 'b34b2b06-49c0-493e-aa07-223b91db6702'
const callDock = (page) => page.getByTestId('call-dock')
const ticketState = async (agent) =>
  data(await request(agent, `/api/v1/conversations/${ticket}/call-status`), 'ticket call status')

test('one-time ticket invite requires admission and connects guest media', { timeout: 100000 }, async (t) => {
  const browser = await launch()
  t.after(() => browser.close())
  const agent = await login(browser, 1)
  const host = agent.page
  await host.goto(`/inboxes/assigned/conversation/${ticket}`)
  await host.getByTestId('ticket-call-menu').click()
  await host.getByTestId('ticket-call-video').click()
  await host.getByTestId('call-join-confirm').click()
  await host.locator('[data-testid="call-dock"][data-state="connected"]').waitFor()
  const { call_id: id } = await ticketState(agent)
  assert.ok(id, 'Ticket has no active call')

  await host.getByTestId('call-compact').click()
  await host.getByTestId('ticket-call-menu').click()
  await host.getByTestId('ticket-invite').click()
  const invitation = host.getByTestId('ticket-invite-url')
  await invitation.waitFor()
  const link = new URL(await invitation.inputValue(), baseURL.origin)
  assert.ok(link.origin === baseURL.origin && link.pathname === '/guest/call' && link.hash,
    'Expected a same-origin guest link with a fragment')
  const guest = await newBrowser(browser)
  try {
    await guest.page.goto(link.href)
  } catch {
    assert.fail('Failed to open the ticket invitation in the guest browser')
  }
  await guest.page.getByTestId('guest-camera').check()
  await guest.page.getByTestId('guest-join').click()
  await guest.page.getByTestId('guest-waiting').waitFor()
  assert.ok(!new URL(guest.page.url()).hash, 'Guest page must clear the invitation fragment')
  assert.equal(await callDock(guest.page).count(), 0, 'Guest connected before admission')
  const staffAPI = await request(guest, '/api/v1/chats')
  assert.ok([401, 403].includes(staffAPI.status()), 'Guest must have no staff chat session')

  await until('Host did not receive guest request', async () => (await ticketState(agent)).waiting)
  const admit = host.getByTestId('ticket-admit')
  const menu = host.getByTestId('ticket-call-menu')
  if ((await menu.getAttribute('aria-expanded')) !== 'true') await menu.click()
  await admit.waitFor()
  const hostCode = await host.getByRole('status').filter({ hasText: 'A guest is waiting' }).locator('strong').innerText()
  const guestCode = await guest.page.getByTestId('guest-waiting').locator('strong').innerText()
  assert.ok(hostCode.length === 6 && hostCode === guestCode, 'Confirmation codes must match')
  await admit.click()
  await guest.page.locator('[data-testid="call-dock"][data-state="connected"]').waitFor()
  const bounds = await callDock(guest.page).boundingBox()
  assert.ok(bounds && bounds.y >= 0 && bounds.y + bounds.height <= guest.page.viewportSize().height,
    'Guest call controls must appear inside the viewport without scrolling')
  await host.keyboard.press('Escape')
  await host.getByTestId('call-compact').click()
  await proveMedia([host, guest.page], { video: true, name: 'ticket-guest-video' })

  const apiPath = `/api/v1/calls/${id}`
  const current = async () => data(await request(agent, apiPath), 'ticket call history')
  await until('Ticket call was not active with two participants', async () => {
    const state = await current()
    return state.count === 2 && state.state === 'active'
  })

  // Repeat redemption while the original call is still open.
  const replay = await newBrowser(browser)
  try {
    await replay.page.goto(link.href)
  } catch {
    assert.fail('Failed to open the consumed invitation in the replay browser')
  }
  await replay.page.getByTestId('guest-join').click()
  await replay.page.getByRole('alert').filter({ hasText: /invitation is unavailable/i }).waitFor()
  assert.equal(await callDock(replay.page).count(), 0)
  await replay.context.close()

  await guest.page.getByTestId('call-leave').click()
  await callDock(guest.page).waitFor({ state: 'hidden' })
  await host.getByTestId('call-end').click()
  await host.getByTestId('call-end-confirm').click()
  await callDock(host).waitFor({ state: 'hidden' })
  const ended = await until('Ticket call did not end', async () => {
    const state = await current()
    return state.state === 'ended' && state
  })
  assert.equal(ended.conversation_uuid, ticket)
  assert.equal(ended.kind, 'ticket')
  assert.equal(ended.participants.length, 2)
})
