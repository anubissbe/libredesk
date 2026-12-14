import assert from 'node:assert/strict'
import { test } from 'node:test'
import { baseURL, data, launch, login, newBrowser, proveMedia, request, until } from './browser.js'

const inbox = '40db5a8b-14f4-4c98-b52d-df18a7efd390'

test('embedded website chat requests audio and hands off to the customer tab', { timeout: 125000 }, async (t) => {
  const browser = await launch()
  t.after(() => browser.close())
  // Use an independent agent so an interrupted ticket test cannot hold this seat.
  const agent = await login(browser, 4)
  const visitor = await newBrowser(browser)
  const host = agent.page
  const site = visitor.page

  // Only the website around the real widget is a fixture. The loader, frame,
  // session, conversation, messages, agent view and media all use the app.
  const siteURL = new URL('/qa-embed', baseURL).href
  await site.route(siteURL, route => route.fulfill({
    contentType: 'text/html',
    body: `<!doctype html><html lang="en"><body><h1>Customer support</h1>
      <script>window.LibredeskSettings={baseURL:location.origin,inboxID:'${inbox}'}</script>
      <script src="/widget.js"></script></body></html>`
  }))
  await site.goto(siteURL)
  await site.locator('[aria-controls="libredesk-widget-' + inbox + '"]').click()
  const chat = site.frameLocator('iframe[src*="/widget?inbox_id="]')
  await chat.getByText('Ask for support', {exact:true}).click()
  await chat.locator('textarea').fill('Can we talk about my support request?')
  const [initiated] = await Promise.all([
    site.waitForResponse(r => r.url().endsWith('/api/v1/widget/chat/conversations/init') && r.request().method() === 'POST'),
    chat.getByRole('button', {name:'Send',exact:true}).click()
  ])
  const ticket = (await data(initiated, 'widget conversation')).conversation.uuid
  assert.ok(ticket)
  const status = async () => data(await request(agent, '/api/v1/conversations/' + ticket + '/call-status'), 'widget request')
  await chat.getByTestId('widget-request').click()
  await until('No customer request at the agent', async () => (await status()).requested)
  await host.goto('/inboxes/all/conversation/' + ticket)
  await host.getByTestId('ticket-call-menu').click()
  await host.getByText('Customer requested a call', {exact:true}).waitFor()
  await host.getByTestId('ticket-call-audio').click()
  await host.getByTestId('call-join-confirm').click()
  await host.locator('[data-testid="call-dock"][data-state="connected"]').waitFor()
  const id = (await status()).call_id
  assert.ok(id)
  await chat.getByTestId('widget-join').click()
  const [customer] = await Promise.all([
    visitor.context.waitForEvent('page'),
    chat.getByTestId('widget-open-call').click()
  ])
  await customer.getByTestId('guest-join').waitFor()
  assert.equal(new URL(customer.url()).pathname, '/guest/call')
  assert.equal(new URL(customer.url()).hash, '')
  await customer.getByTestId('guest-join').click()
  await customer.locator('[data-testid="call-dock"][data-state="connected"]').waitFor()
  assert.equal(await customer.getByTestId('guest-waiting').count(), 0)
  await proveMedia([host, customer], {video:false, name:'widget-audio'})
  await until('Customer attendance was not confirmed', async () => {
    const call = await data(await request(agent, '/api/v1/calls/' + id), 'widget attendance')
    return call.state === 'active' && call.count === 2
  })
  await host.getByTestId('call-end').click()
  await host.getByTestId('call-end-confirm').click()
  await customer.getByTestId('call-dock').waitFor({state:'hidden'})
  await customer.close()
  await site.bringToFront()
  await chat.getByTestId('widget-request').waitFor()
  assert.ok(!(await status()).call_id)
})
