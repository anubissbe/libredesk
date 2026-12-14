import { computed, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { defineStore } from 'pinia'
import { http } from '@main/api'
import { callError, deviceError, isOpenCall } from './callDetails.js'

const api = '/api/v1/calls'
const pollInterval = 10_000

function uuid() {
  if (globalThis.crypto.randomUUID) return globalThis.crypto.randomUUID()
  const bytes = globalThis.crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 15) | 64
  bytes[8] = (bytes[8] & 63) | 128
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('')
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-')
}

export const useCalls = defineStore('collabCalls', () => {
  const items = ref([])
  const current = ref(null)
  const prejoin = ref(null)
  const joining = ref(false)
  const leaving = ref(false)
  const actor = ref(null)
  const guest = ref(false)
  const phase = ref('idle')
  const compact = ref(false)
  const notice = ref('')
  const mediaError = ref('')
  const loadError = ref('')
  const loading = ref(false)
  const audioBlocked = ref(false)
  const devices = ref([])
  const selections = ref({ videoinput: '', audioinput: '', audiooutput: '' })
  const participants = shallowRef([])
  const speakers = shallowRef([])
  const previewStream = shallowRef(null)
  const previewPending = ref(false)
  const mediaPending = ref({})
  const declined = ref(new Set())
  const attended = new Set()
  const ringClock = ref(Date.now())

  // Keep the LiveKit objects and access credentials out of the reactive store.
  let session = null
  let previewRequest = 0
  let historyRequest = null
  let refreshRequested = false
  let watcherVersion = 0
  let poll
  let ringTimer
  let mounted = false

  const incoming = computed(() => {
    if (!actor.value || guest.value || current.value || prejoin.value || joining.value || leaving.value) return null
    return items.value.find((call) =>
      call.state === 'ringing' &&
      (!call.ring_until || Date.parse(call.ring_until) > Math.max(ringClock.value, Date.now())) &&
      String(call.host_id) !== String(actor.value) &&
      !call.declined &&
      !declined.value.has(call.id) &&
      !attended.has(call.id) &&
      !call.participants?.some(({ id }) => String(id) === String(actor.value))
    ) ?? null
  })

  watch(incoming, (call) => {
    clearTimeout(ringTimer)
    if (call?.ring_until) {
      ringTimer = setTimeout(() => { ringClock.value = Date.now() }, Math.max(0, Date.parse(call.ring_until) - Date.now()))
    }
  })

  const local = computed(() => participants.value.find((person) => person.local))
  const share = computed(() => participants.value.find((person) => person.sharing))
  const isHost = computed(() =>
    !guest.value && !!current.value && String(current.value.host_id) === String(actor.value)
  )

  function remember(call) {
    const index = items.value.findIndex(({ id }) => id === call.id)
    if (index < 0) items.value.unshift(call)
    else items.value.splice(index, 1, call)
  }

  async function refresh() {
    if (guest.value) return
    if (historyRequest) {
      refreshRequested = true
      return historyRequest
    }

    const version = watcherVersion
    const observed = session
    const wait = async () => {
      loading.value = true
      try {
        const response = await http.get(api)
        if (guest.value || version !== watcherVersion) return
        const data = response.data?.data
        items.value = Array.isArray(data) ? data : []
        loadError.value = ''
        if (observed && observed === session && !leaving.value) {
          const updated = items.value.find(({ id }) => id === observed.call.id)
          if (isOpenCall(updated)) current.value = updated
          else closeSession(observed, 'This call has ended.', 'ended')
        }
      } catch {
        if (version === watcherVersion) loadError.value = 'Could not load calls. Try again.'
      }
    }

    historyRequest = wait()
    try {
      await historyRequest
    } finally {
      historyRequest = null
      loading.value = false
      if (refreshRequested) {
        refreshRequested = false
        if (mounted && !guest.value) void refresh()
      }
    }
  }

  function onCollab(event) {
    if (event.detail?.type === 'call.updated') void refresh()
  }

  function onVisibility() {
    if (document.visibilityState === 'visible') void refresh()
  }

  function monitor(userID) {
    if (mounted) stopMonitoring()
    if (guest.value || !userID) return
    actor.value = userID
    mounted = true
    ++watcherVersion
    window.addEventListener('ld:collab', onCollab)
    document.addEventListener('visibilitychange', onVisibility)
    poll = window.setInterval(onVisibility, pollInterval)
    void refresh()
  }

  function stopMonitoring() {
    if (!mounted) return
    mounted = false
    ++watcherVersion
    window.removeEventListener('ld:collab', onCollab)
    document.removeEventListener('visibilitychange', onVisibility)
    window.clearInterval(poll)
    actor.value = null
    items.value = []
    declined.value = new Set()
    attended.clear()
    notice.value = ''
    cancelPrejoin()
    if (session && !session.guest) {
      const active = session
      closeSession(active)
      void releaseSeat(active)
    }
  }

  async function loadDevices() {
    if (!navigator.mediaDevices?.enumerateDevices) return
    try {
      devices.value = await navigator.mediaDevices.enumerateDevices()
    } catch {
      devices.value = []
    }
  }

  function stopPreview() {
    ++previewRequest
    previewStream.value?.getTracks().forEach((track) => track.stop())
    previewStream.value = null
    previewPending.value = false
  }

  function cancelPrejoin() {
    stopPreview()
    prejoin.value = null
    mediaError.value = ''
  }

  async function preview() {
    const draft = prejoin.value
    if (!draft || joining.value) return
    stopPreview()
    if (!draft.microphone && !draft.camera) return
    if (!navigator.mediaDevices?.getUserMedia) {
      mediaError.value = 'Device access requires a secure browser connection.'
      return
    }

    const request = previewRequest
    const input = (kind) => selections.value[kind] ? { deviceId: { exact: selections.value[kind] } } : true
    previewPending.value = true
    mediaError.value = ''
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: draft.microphone && input('audioinput'),
        video: draft.camera && input('videoinput')
      })
      if (request === previewRequest) {
        previewStream.value = stream
        void loadDevices()
      } else {
        stream.getTracks().forEach((track) => track.stop())
      }
    } catch (error) {
      if (request === previewRequest) mediaError.value = deviceError(error)
    } finally {
      if (request === previewRequest) previewPending.value = false
    }
  }

  function openPrejoin({ mode, call, path }) {
    if (guest.value) return false
    if (call && current.value?.id === call.id) {
      compact.value = false
      return true
    }
    if (current.value || joining.value || leaving.value) {
      notice.value = 'Leave your current call before joining another.'
      return false
    }
    if (call && !isOpenCall(call)) {
      notice.value = 'This call has ended.'
      return false
    }
    if (call && call.count >= call.capacity) {
      notice.value = 'This call has reached its participant limit.'
      return false
    }

    cancelPrejoin()
    notice.value = ''
    prejoin.value = {
      call, path, mode, microphone: true, camera: mode === 'video', requestID: uuid()
    }
    void loadDevices()
    return true
  }

  function join(call) {
    return openPrejoin({ call, mode: call.mode })
  }

  function start(threadID, mode) {
    return openPrejoin({ mode, path: `/api/v1/chats/${threadID}/calls` })
  }

  function startTicket(conversationUUID, mode) {
    return openPrejoin({ mode, path: `/api/v1/conversations/${conversationUUID}/calls` })
  }

  async function decline(call) {
    if (guest.value || declined.value.has(call.id)) return
    declined.value.add(call.id)
    try {
      await http.post(`${api}/${call.id}/decline`, {})
      void refresh()
    } catch (error) {
      declined.value.delete(call.id)
      notice.value = callError(error, 'Could not decline this call. Try again.')
    }
  }

  function syncParticipants(active) {
    if (session !== active || !active.room) return
    const { room, sdk } = active
    const { Camera, Microphone, ScreenShare, ScreenShareAudio } = sdk.Track.Source
    participants.value = [room.localParticipant, ...room.remoteParticipants.values()].slice(0, 20)
      .map((person) => {
        const track = (source, keepMuted = false) => {
          const publication = person.getTrackPublication(source)
          return keepMuted || !publication?.isMuted ? publication?.track : undefined
        }
        const local = person === room.localParticipant
        const cameraTrack = track(Camera)
        const screenTrack = track(ScreenShare)
        return {
          id: person.identity,
          name: person.name || (local ? 'You' : 'Participant'),
          local,
          microphone: person.isMicrophoneEnabled,
          camera: person.isCameraEnabled,
          sharing: person.isScreenShareEnabled,
          cameraTrack,
          screenTrack,
          audioTracks: local ? [] : [track(Microphone, true), track(ScreenShareAudio, true)].filter(Boolean)
        }
      })
    audioBlocked.value = !room.canPlaybackAudio
  }

  function attachRoom(active, sdk) {
    const { Room, RoomEvent, VideoPresets } = sdk
    const options = {
      adaptiveStream: true,
      dynacast: true,
      videoCaptureDefaults: { resolution: VideoPresets.h720.resolution },
      publishDefaults: {
        simulcast: true,
        videoSimulcastLayers: [VideoPresets.h180, VideoPresets.h360]
      }
    }
    const room = new Room(options)
    active.room = room
    active.sdk = sdk
    const sync = () => syncParticipants(active)
    const listen = (event, handler) => {
      room.on(event, handler)
      active.unbind.push(() => room.off(event, handler))
    }

    for (const event of [
      RoomEvent.ParticipantConnected, RoomEvent.ParticipantDisconnected, RoomEvent.ParticipantNameChanged,
      RoomEvent.TrackPublished, RoomEvent.TrackUnpublished, RoomEvent.TrackSubscribed,
      RoomEvent.TrackUnsubscribed, RoomEvent.TrackMuted, RoomEvent.TrackUnmuted,
      RoomEvent.LocalTrackPublished, RoomEvent.LocalTrackUnpublished,
      RoomEvent.AudioPlaybackStatusChanged
    ]) listen(event, sync)

    listen(RoomEvent.ActiveSpeakersChanged, (people) => {
      if (session === active) speakers.value = people.map(({ identity }) => identity)
    })
    listen(RoomEvent.Reconnecting, () => {
      if (session === active) phase.value = 'reconnecting'
    })
    listen(RoomEvent.Reconnected, () => {
      if (session !== active) return
      phase.value = 'connected'
      sync()
      if (!active.guest) void refresh()
    })
    listen(RoomEvent.Disconnected, (reason) => {
      if (session !== active || !active.connected) return
      const ended = reason === sdk.DisconnectReason?.ROOM_DELETED
      closeSession(
        active,
        ended ? 'This call has ended.' : 'The media connection was lost. Open the call to try again.',
        ended ? 'ended' : 'disconnected'
      )
      if (!active.guest) void releaseSeat(active).then(refresh)
    })
    return room
  }

  function createSession(call, guestMode = false, sessionID = uuid()) {
    const active = { call, id: sessionID, guest: guestMode, granted: false, connected: false, unbind: [] }
    session = active
    current.value = call
    phase.value = 'connecting'
    compact.value = false
    return active
  }

  function closeSession(active, message = '', reason = 'left') {
    if (active !== session) return
    session = null
    current.value = null
    phase.value = 'idle'
    participants.value = []
    speakers.value = []
    audioBlocked.value = false
    mediaPending.value = {}
    notice.value = message

    active.unbind.forEach((unbind) => unbind())
    if (active.room) void active.room.disconnect().catch(() => {})
    if (active.guest) {
      window.dispatchEvent(new CustomEvent('ld:guest-left', {
        detail: { call_id: active.call.id, session_id: active.id, reason }
      }))
    }
  }

  async function releaseSeat(active) {
    if (active.guest || !active.granted || active.released) return
    active.released = true
    try {
      await http.post(`${api}/${active.call.id}/leave`, { session_id: active.id })
    } catch (error) {
      if (error?.response?.status !== 404 && error?.response?.status !== 409) {
        notice.value = callError(error, 'You left the media room. Call status will update shortly.')
      }
    }
  }

  async function connect(active, credentials, intent) {
    if (!credentials?.token || !credentials?.url) throw new Error('Missing media credentials')
    const sdk = await import('livekit-client')
    if (session !== active) return false
    const room = attachRoom(active, sdk)
    await room.connect(credentials.url, credentials.token)
    if (session !== active) {
      await room.disconnect()
      return false
    }

    active.connected = true
    phase.value = 'connected'
    syncParticipants(active)
    void loadDevices()
    if (selections.value.audiooutput) void chooseDevice('audiooutput', selections.value.audiooutput)
    const choices = [
      ['microphone', intent.microphone],
      ['camera', intent.camera]
    ]
    for (const [kind, enabled] of choices) {
      if (enabled && session === active) void updateMedia(kind, true)
    }
    return true
  }

  async function confirmJoin() {
    const draft = prejoin.value
    if (!draft || joining.value || leaving.value || session) return false
    const version = watcherVersion
    joining.value = true
    notice.value = ''
    mediaError.value = ''
    stopPreview()
    let active
    try {
      let call = draft.call
      if (!call) {
        const response = await http.post(draft.path, { mode: draft.mode, request_id: draft.requestID })
        if (version !== watcherVersion) return false
        call = response.data.data
        remember(call)
        draft.call = call
      }

      active = createSession(call)
      const response = await http.post(`${api}/${call.id}/join`, { session_id: active.id })
      active.granted = true
      if (session !== active) {
        await releaseSeat(active)
        return false
      }
      const connected = await connect(active, response.data?.data, draft)
      if (connected) {
        attended.add(call.id)
        prejoin.value = null
        void refresh()
      }
      return connected
    } catch (error) {
      if (active) {
        closeSession(active)
        await releaseSeat(active)
      }
      if (version === watcherVersion && prejoin.value) {
        mediaError.value = callError(error, 'Could not connect to the call. Try again.')
        void refresh()
      }
      return false
    } finally {
      joining.value = false
    }
  }

  async function connectGuest(call, credentials, devices) {
    if (session || joining.value || leaving.value) return false
    stopMonitoring()
    guest.value = true
    const active = createSession(call, true, credentials?.session_id)
    joining.value = true
    try {
      return await connect(active, credentials, devices ?? { microphone: true, camera: call.mode === 'video' })
    } catch {
      closeSession(active, 'Could not connect to the call.', 'connection_failed')
      return false
    } finally {
      joining.value = false
    }
  }

  function disconnectGuest() {
    if (session?.guest) void leave()
    guest.value = false
  }

  async function leave() {
    const active = session
    if (!active || leaving.value) return
    leaving.value = true
    cancelPrejoin()
    closeSession(active)
    try {
      await releaseSeat(active)
      if (!active.guest) void refresh()
    } finally {
      leaving.value = false
    }
  }

  async function end() {
    const active = session
    if (!active || !isHost.value || leaving.value) return false
    leaving.value = true
    try {
      await http.post(`${api}/${active.call.id}/end`, { session_id: active.id })
      closeSession(active, 'This call has ended.', 'ended')
      void refresh()
      return true
    } catch (error) {
      notice.value = callError(error, 'Could not end the call. Try again.')
      return false
    } finally {
      leaving.value = false
    }
  }

  async function updateMedia(kind, enabled) {
    const active = session
    if (!active?.connected || mediaPending.value[kind]) return
    if (kind === 'screen' && enabled && share.value && !share.value.local) return
    const person = active.room.localParticipant
    const deviceKind = kind === 'microphone' ? 'audioinput' : 'videoinput'
    const deviceId = selections.value[deviceKind]
    const methods = {
      microphone: () => person.setMicrophoneEnabled(enabled, deviceId ? { deviceId: { exact: deviceId } } : {}),
      camera: () => person.setCameraEnabled(enabled, deviceId ? { deviceId: { exact: deviceId } } : {}),
      screen: () => person.setScreenShareEnabled(enabled)
    }

    mediaPending.value[kind] = true
    mediaError.value = ''
    try {
      await methods[kind]()
      if (session !== active) return
      syncParticipants(active)
      void loadDevices()
    } catch (error) {
      if (session === active) {
        const name = kind === 'screen' ? 'screen sharing' : kind
        mediaError.value = `Could not update ${name}. ${deviceError(error)}`
      }
    } finally {
      if (session === active) mediaPending.value[kind] = false
    }
  }

  async function chooseDevice(kind, id) {
    const previous = selections.value[kind]
    selections.value[kind] = id
    stopPreview()
    if (!session?.connected) return
    const active = session
    try {
      const defaultCamera = devices.value.find(({ kind, deviceId }) => kind === 'videoinput' && deviceId)?.deviceId
      const target = id || (kind === 'videoinput' ? defaultCamera : null) || 'default'
      if (!await active.room.switchActiveDevice(kind, target)) throw new Error('Device unavailable')
    } catch (error) {
      if (session !== active || selections.value[kind] !== id) return
      selections.value[kind] = previous
      mediaError.value = `Could not select the device. ${deviceError(error)}`
    }
  }

  async function enableAudio() {
    const active = session
    try {
      await active?.room?.startAudio()
    } catch {
      if (active === session) mediaError.value = 'Your browser is blocking call audio. Try again.'
    }
  }

  onScopeDispose(() => {
    clearTimeout(ringTimer)
    stopMonitoring()
    disconnectGuest()
  })

  return {
    items, current, prejoin, joining, leaving, actor, guest, phase, compact, incoming, isHost,
    notice, mediaError, loadError, loading, audioBlocked, mediaPending, participants, speakers,
    local, share, devices, selections, previewStream, previewPending, monitor, stopMonitoring,
    refresh, start, startTicket, join, decline, confirmJoin, cancelPrejoin, connectGuest, disconnectGuest, leave,
    end, loadDevices, chooseDevice, updateMedia, enableAudio, preview, stopPreview
  }
})
