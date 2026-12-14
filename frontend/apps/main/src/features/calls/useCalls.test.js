import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { http } from '@main/api'
import { Room, RoomEvent, Track } from 'livekit-client'
import { callDuration, missedCall } from './callDetails.js'
import { useCalls } from './useCalls.js'

vi.mock('@main/api', () => ({ http: { get: vi.fn(), post: vi.fn() } }))

vi.mock('livekit-client', async () => {
  const { EventEmitter } = await import('node:events')
  const events = [
    'ParticipantConnected', 'ParticipantDisconnected', 'ParticipantNameChanged', 'TrackPublished',
    'TrackUnpublished', 'TrackSubscribed', 'TrackUnsubscribed', 'TrackMuted', 'TrackUnmuted',
    'LocalTrackPublished', 'LocalTrackUnpublished', 'AudioPlaybackStatusChanged',
    'ActiveSpeakersChanged', 'Reconnecting', 'Reconnected', 'Disconnected'
  ]
  const RoomEvent = Object.fromEntries(events.map((event) => [event, event]))
  const Source = {
    Camera: 'camera', Microphone: 'microphone', ScreenShare: 'screen_share', ScreenShareAudio: 'screen_share_audio'
  }
  class Room extends EventEmitter {
    static latest
    remoteParticipants = new Map()
    localParticipant = {
      identity: 'local',
      name: 'Local agent',
      getTrackPublication: () => undefined,
      setCameraEnabled: vi.fn(),
      setMicrophoneEnabled: vi.fn()
    }
    canPlaybackAudio = true
    connect = vi.fn().mockResolvedValue(undefined)
    disconnect = vi.fn().mockResolvedValue(undefined)

    constructor() {
      super()
      Room.latest = this
    }
  }
  return {
    Room, RoomEvent, Track: { Source },
    DisconnectReason: { ROOM_DELETED: 5 },
    VideoPresets: { h720: { resolution: {} }, h180: {}, h360: {} }
  }
})

const call = {
  id: 'group-call', thread_id: 'thread', title: 'Support', state: 'ringing', host_id: 17,
  mode: 'video', kind: 'group', capacity: 20, count: 1, participants: [{ id: 17, name: 'Host' }]
}
const credentials = { token: 'test-token', url: 'wss://livekit.invalid' }
const envelope = (data) => ({ data: { data } })

let calls
let browser
beforeEach(() => {
  setActivePinia(createPinia())
  calls = useCalls()
  browser = new EventTarget()
  browser.setInterval = setInterval
  browser.clearInterval = clearInterval
  vi.stubGlobal('window', browser)
  vi.stubGlobal('document', Object.assign(new EventTarget(), { visibilityState: 'visible' }))
  http.get.mockReset().mockResolvedValue(envelope([call]))
  http.post.mockReset().mockImplementation((path) => {
    if (path.endsWith('/join')) return Promise.resolve(envelope(credentials))
    if (path.endsWith('/calls')) return Promise.resolve(envelope(call))
    return Promise.resolve(envelope(true))
  })
})

afterEach(async () => {
  if (calls.current) await calls.leave()
  calls.stopMonitoring()
  calls.$dispose()
  vi.unstubAllGlobals()
})

describe('call lifecycle', () => {
  it('keeps start local until confirmation, then joins and connects with the server credentials', async () => {
    calls.start('thread', 'video')
    expect(http.post).not.toHaveBeenCalled()
    expect(await calls.confirmJoin()).toBe(true)
    expect(http.post).toHaveBeenNthCalledWith(1, '/api/v1/chats/thread/calls', {
      mode: 'video', request_id: expect.any(String)
    })
    expect(http.post).toHaveBeenNthCalledWith(2, '/api/v1/calls/group-call/join', {
      session_id: expect.any(String)
    })
    expect(Room.latest.connect).toHaveBeenCalledWith(credentials.url, credentials.token)
    expect(Room.latest.localParticipant.setMicrophoneEnabled).toHaveBeenCalledWith(true, {})
    expect(Room.latest.localParticipant.setCameraEnabled).toHaveBeenCalledWith(true, {})
  })

  it('reacts to inbound calls and server invalidation, without replacing the room during reconnect', async () => {
    calls.monitor(27)
    await calls.refresh()
    expect(calls.incoming?.id).toBe(call.id)
    calls.join(calls.incoming)
    expect(calls.incoming).toBeNull()
    await calls.confirmJoin()
    await vi.waitFor(() => expect(calls.loading).toBe(false))
    const room = Room.latest
    room.emit(RoomEvent.Reconnecting)
    expect(calls.phase).toBe('reconnecting')
    room.emit(RoomEvent.Reconnected)
    expect(calls.phase).toBe('connected')
    await vi.waitFor(() => expect(calls.loading).toBe(false))
    expect(Room.latest).toBe(room)
    http.get.mockResolvedValue(envelope([{ ...call, state: 'ended' }]))
    browser.dispatchEvent(new CustomEvent('ld:collab', { detail: { type: 'call.updated' } }))
    await vi.waitFor(() => expect(calls.current).toBeNull())
    expect(room.disconnect).toHaveBeenCalledOnce()
  })

  it('releases the reserved seat with the same session if the user leaves during join', async () => {
    let finishJoin
    http.post.mockImplementationOnce(() => new Promise((resolve) => { finishJoin = resolve }))
    calls.join(call)
    const result = calls.confirmJoin()
    const { session_id } = http.post.mock.calls[0][1]
    await calls.leave()
    finishJoin(envelope(credentials))
    expect(await result).toBe(false)
    expect(calls.current).toBeNull()
    expect(http.post).toHaveBeenLastCalledWith('/api/v1/calls/group-call/leave', { session_id })
  })

  it('expires the incoming alert while preserving the late-join call', async () => {
    vi.useFakeTimers()
    try {
      const expiry = new Date(Date.now() + 1_000).toISOString()
      http.get.mockResolvedValue(envelope([{ ...call, ring_until: expiry }]))
      calls.monitor(27)
      await calls.refresh()
      expect(calls.incoming?.id).toBe(call.id)
      await vi.advanceTimersByTimeAsync(1_000)
      expect(calls.incoming).toBeNull()
      expect(calls.join(calls.items[0])).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps live media references for three people and preserves remote muted audio bindings', async () => {
    calls.join(call)
    await calls.confirmJoin()
    const room = Room.latest
    const camera = { sid: 'camera-track', source: Track.Source.Camera }
    const microphone = { sid: 'mic-track', source: Track.Source.Microphone }
    for (let index = 0; index < 2; index++) {
      const identity = `remote-${index}`
      room.remoteParticipants.set(identity, {
        identity,
        name: `Agent ${index}`,
        getTrackPublication: (source) => {
          if (source === Track.Source.Camera) return { track: camera }
          if (source === Track.Source.Microphone) return { track: microphone, isMuted: true }
          return undefined
        }
      })
    }
    room.emit(RoomEvent.TrackSubscribed)
    expect(calls.participants).toHaveLength(3)
    expect(calls.participants[0].local).toBe(true)
    expect(calls.participants[2].cameraTrack).toBe(camera)
    expect(calls.participants[2].audioTracks).toEqual([microphone])
    await calls.leave()
    expect(calls.participants).toEqual([])
    expect(room.listenerCount(RoomEvent.TrackSubscribed)).toBe(0)
  })

  it('uses the guest credentials and emits the guest session on exit without staff traffic', async () => {
    const guestLeft = vi.fn()
    browser.addEventListener('ld:guest-left', guestLeft)
    const ticketCall = { ...call, conversation_uuid: 'ticket', kind: 'ticket', mode: 'audio' }
    expect(await calls.connectGuest(ticketCall, { ...credentials, session_id: 'guest-session' })).toBe(true)
    expect(Room.latest.localParticipant.setCameraEnabled).not.toHaveBeenCalled()
    await calls.refresh()
    await calls.leave()
    expect(http.get).not.toHaveBeenCalled()
    expect(http.post).not.toHaveBeenCalled()
    expect(guestLeft.mock.calls[0][0].detail).toEqual({
      call_id: call.id, session_id: 'guest-session', reason: 'left'
    })
  })

  it('classifies missed calls for invitees and shows duration after media connected', () => {
    const unanswered = { ...call, reason: 'missed', state: 'ended' }
    expect(missedCall(unanswered, 27)).toBe(true)
    expect(missedCall(unanswered, 17)).toBe(false)
    expect(missedCall({ ...unanswered, declined: true }, 27)).toBe(false)
    expect(callDuration(unanswered)).toBe('')
    expect(callDuration({
      ...unanswered,
      connected_at: '2026-12-14T12:00:00Z',
      ended_at: '2026-12-14T12:01:02Z'
    })).toBe('1m 2s')
  })
})
