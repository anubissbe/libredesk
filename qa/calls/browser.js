import assert from 'node:assert/strict'
import { mkdir, writeFile } from 'node:fs/promises'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium } from 'playwright'

export const baseURL = new URL(process.env.CALLS_BASE_URL ?? 'http://localhost:9000')
assert.match(baseURL.origin, /^https?:\/\/(?:127\.0\.0\.1|localhost|\[::1\])(?::\d+)?$/)
if (baseURL.protocol === 'http:') {
  assert.equal(baseURL.hostname, 'localhost', 'LibreDesk accepts HTTP agent WebSockets on localhost')
}

const password = 'LibreDesk-QA-only!2026'
const websocketNames = new Set(['chat.updated', 'call.updated'])
export const qaName = (number) => 'Call QA 0' + number

export function launch() {
  return chromium.launch({
    args: [
      '--use-fake-device-for-media-stream',
      '--use-fake-ui-for-media-stream',
      '--autoplay-policy=no-user-gesture-required'
    ]
  })
}

export async function newBrowser(browser) {
  const context = await browser.newContext({
    baseURL: baseURL.origin,
    locale: 'en-US',
    viewport: { width: 1600, height: 1000 },
    permissions: ['microphone', 'camera']
  })
  context.setDefaultTimeout(15000)
  // Capture native peer connections for getStats. The app creates and uses all media.
  await context.addInitScript(() => {
    const peers = []
    window.__callsQAConnections = peers
    const Native = window.RTCPeerConnection
    if (!Native) return
    window.RTCPeerConnection = class extends Native {
      constructor(...args) {
        super(...args)
        peers.push(this)
      }
    }
  })

  const page = await context.newPage()
  const events = []
  page.on('response', (response) => {
    const url = new URL(response.url())
    if (url.origin !== baseURL.origin || response.status() < 400) return
    // Report failed application requests without logging IDs, queries or bodies.
    if (/^\/api\/v1\/(?:calls|guest|conversations|chats|widget)\//.test(url.pathname)) {
      console.log('HTTP', response.status(), response.request().method(),
        url.pathname.replace(/[0-9a-f-]{36}/gi, ':id'))
    }
  })
  let agentSocket
  page.on('websocket', (socket) => {
    if (new URL(socket.url()).pathname !== '/ws') return
    agentSocket = socket
    socket.on('framereceived', ({ payload }) => {
      try {
        const event = JSON.parse(payload.toString())
        if (websocketNames.has(event.type)) events.push(event)
      } catch {
        // The socket also carries frames that are not collaboration events.
      }
    })
  })
  return { context, page, events, socketOpen: () => agentSocket && !agentSocket.isClosed() }
}

export async function login(browser, number) {
  const user = await newBrowser(browser)
  const { page } = user
  await page.goto('/')
  await page.locator('#email').fill('calls-qa-0' + number + '@example.test')
  await page.locator('#password').fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await page.waitForURL(/\/inboxes/)
  const identity = await data(await request(user, '/api/v1/agents/me'), 'signed-in agent')
  return { ...user, id: identity.id, name: qaName(number) }
}

export async function request({ context }, path, body) {
  if (body === undefined) return context.request.get(path)
  const csrf = (await context.cookies(baseURL.origin)).find(({ name }) => name === 'csrf_token')
  assert.ok(csrf, 'Logged-in POST must have the CSRF cookie')
  return context.request.post(path, { data: body, headers: { 'X-CSRFTOKEN': csrf.value } })
}

export async function data(response, label) {
  assert.ok(response.ok(), `${label}: HTTP ${response.status()}`)
  return (await response.json()).data
}

export async function until(description, check, timeout = 20000) {
  const deadline = Date.now() + timeout
  do {
    const result = await check()
    if (result) return result
    await delay(250)
  } while (Date.now() < deadline)
  assert.fail(description)
}

async function mediaSnapshot(page) {
  return page.evaluate(async () => {
    const grid = document.querySelector('[data-testid="call-grid"]')
    const trackId = (element, kind) => {
      if (element.paused || element.readyState < 2) return
      if (kind === 'video' && (!element.videoWidth || !element.videoHeight)) return
      return element.srcObject?.getTracks().find((track) =>
        track.kind === kind && track.readyState === 'live' && !track.muted)?.id
    }
    const videos = grid?.querySelectorAll('[data-testid="call-participant"] video') ?? []
    const localVideo = grid?.querySelector('[data-local="true"] video')
    const remoteVideos = grid?.querySelectorAll('[data-local="false"] video') ?? []
    const shared = document.querySelector('[data-testid="call-focused"] video')
    const sharedId = shared && trackId(shared, 'video')
    const audio = document.querySelectorAll('[data-testid="call-audio"]')
    const trackIds = [
      sharedId,
      ...Array.from(remoteVideos, (element) => trackId(element, 'video')),
      ...Array.from(audio, (element) => trackId(element, 'audio'))
    ].filter(Boolean)

    // LiveKit can use separate peer connections for publishing and receiving.
    const peers = window.__callsQAConnections.filter((peer) => peer.connectionState === 'connected')
    const received = Object.create(null)
    for (const peer of peers) {
      const reports = await peer.getStats()
      for (const report of reports.values()) {
        if (report.type !== 'inbound-rtp' || !trackIds.includes(report.trackIdentifier)) continue
        received[report.trackIdentifier] = {
          kind: report.trackIdentifier === sharedId ? 'screen' : report.kind,
          bytes: report.bytesReceived,
          units: report.kind === 'video' ? report.framesDecoded : report.totalSamplesReceived
        }
      }
    }
    return {
      tiles: grid?.querySelectorAll('[data-testid="call-participant"]').length ?? 0,
      localVideo: !!localVideo && !!trackId(localVideo, 'video'),
      sharedVideo: !!sharedId,
      videoElements: videos.length,
      audioElements: audio.length,
      received
    }
  })
}

// During a screen share the first browser presents. All other browsers must
// decode an additional stream, separate from the camera tiles in the grid.
export async function proveMedia(pages, { video, name, sharing = false }) {
  const remoteCount = pages.length - 1
  let previous = await Promise.all(pages.map(mediaSnapshot))
  let summaries = []
  try {
    await until(`Expected each browser to receive ${remoteCount} advancing stream(s) per enabled media kind`, async () => {
      const samples = await Promise.all(pages.map(mediaSnapshot))
      summaries = samples.map((sample, index) => {
        const advancing = Object.entries(sample.received).filter(([id, stat]) => {
          const before = previous[index].received[id]
          return before && stat.bytes > before.bytes && stat.units > before.units
        }).map(([, stat]) => stat.kind)
        return {
          tiles: sample.tiles,
          localVideo: sample.localVideo,
          sharedVideo: sample.sharedVideo,
          advancingScreen: advancing.filter((kind) => kind === 'screen').length,
          videoElements: sample.videoElements,
          audioElements: sample.audioElements,
          advancingAudio: advancing.filter((kind) => kind === 'audio').length,
          advancingVideo: advancing.filter((kind) => kind === 'video').length
        }
      })
      previous = samples
      return summaries.every((summary, index) =>
        summary.tiles === pages.length &&
        summary.localVideo === video &&
        summary.sharedVideo === sharing &&
        summary.advancingScreen === (sharing && index > 0 ? 1 : 0) &&
        summary.videoElements === (video ? pages.length : 0) &&
        summary.audioElements === remoteCount &&
        summary.advancingAudio === remoteCount &&
        summary.advancingVideo === (video ? remoteCount : 0))
    })
  } finally {
    const dir = new URL('./test-results/', import.meta.url)
    await mkdir(dir, { recursive: true })
    console.log('Media', name, JSON.stringify(summaries.map((sample) => ({
      audio: sample.advancingAudio, camera: sample.advancingVideo, screen: sample.advancingScreen
    }))))
    await writeFile(new URL(name + '.json', dir), JSON.stringify(summaries, null, 2) + '\n')
  }
}
