const openStates = new Set(['creating', 'ringing', 'connecting', 'active', 'recovering'])

export function isOpenCall(call) {
  return openStates.has(call?.state)
}

export function callTitle(call) {
  return call?.title || (call?.conversation_uuid ? 'Customer call' : 'Call')
}

export function callContext(call) {
  if (call.conversation_uuid) return { name: 'inbox-conversation', params: { uuid: call.conversation_uuid } }
  if (call.thread_id) return { name: 'chats', params: { thread: call.thread_id } }
}

export function callStatus(call) {
  if (isOpenCall(call)) {
    if (call.state === 'ringing') return 'Ringing'
    if (call.state === 'recovering') return 'Reconnecting'
    return call.state === 'active' ? 'Active' : 'Connecting'
  }

  switch (call.reason) {
    case 'missed': return 'Unanswered'
    case 'declined': return 'Declined'
    case 'cancelled': return 'Cancelled'
    case 'membership_changed': return 'Closed after a membership change'
    case 'media_unavailable': return 'Media unavailable'
    default: return call.state === 'failed' ? 'Failed' : 'Ended'
  }
}

export function missedCall(call, actor) {
  return !!actor &&
    String(call.host_id) !== String(actor) &&
    call.reason === 'missed' &&
    !call.declined &&
    !call.participants?.some(({ id }) => String(id) === String(actor))
}

export function callDuration(call) {
  if (!call.connected_at || !call.ended_at) return ''
  const seconds = Math.floor((Date.parse(call.ended_at) - Date.parse(call.connected_at)) / 1000)
  if (!Number.isFinite(seconds) || seconds < 0) return ''
  const minutes = Math.floor(seconds / 60)
  return minutes ? `${minutes}m ${seconds % 60}s` : `${seconds}s`
}

export function callError(error, fallback) {
  const data = error?.response?.data
  switch (data?.message ?? data?.data?.message) {
    case 'call_full':
    case 'full': return 'This call has reached its participant limit.'
    case 'call_busy':
    case 'busy': return 'You are already in another call.'
    case 'call_forbidden':
    case 'not_allowed':
    case 'forbidden': return 'You no longer have access to this call.'
    case 'call_conflict':
    case 'conflict':
    case 'call_not_found':
    case 'not_found': return 'This call is no longer available.'
    case 'call_unavailable':
    case 'media_unavailable':
    case 'unavailable': return 'Calling is temporarily unavailable.'
    default: return fallback
  }
}

export function deviceError(error) {
  switch (error?.name) {
    case 'NotAllowedError':
    case 'PermissionDeniedError': return 'Check your browser permissions and try again.'
    case 'NotFoundError':
    case 'DevicesNotFoundError': return 'Connect the device or choose another one.'
    case 'NotReadableError':
    case 'TrackStartError': return 'Check whether the device is in use by another application.'
    default: return 'Check that your device is available and try again.'
  }
}
