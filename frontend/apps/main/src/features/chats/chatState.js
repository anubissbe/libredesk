export const PAGE_SIZE = 100
export const TITLE_LIMIT = 120
export const MESSAGE_LIMIT = 8000

export const exceedsLimit = (value, limit) =>
  Array.from(value.trim()).length > limit

export const initials = (name = '') =>
  name
    .trim()
    .split(/\s+/)
    .slice(0, 2)
    .map((part) => part[0] ?? '')
    .join('')
    .toLocaleUpperCase()

export const availability = (status) =>
  status?.startsWith('away') ? 'away' : status

export const chatError = (error, fallback) => {
  const code = error?.response?.data?.message
  if (code === 'conflict' || error?.response?.status === 409) {
    return 'The chat has changed. Check the current members and try again.'
  }
  if ([403, 404].includes(error?.response?.status))
    return 'This chat is no longer available.'
  if (error?.response?.status === 429)
    return 'Too many requests. Try again in a moment.'
  return fallback
}

export const hasLostAccess = (error) =>
  [401, 403, 404].includes(error?.response?.status)

export function mergeMessages(current, incoming) {
  const bySequence = new Map(current.map((message) => [message.seq, message]))
  for (const message of incoming) bySequence.set(message.seq, message)
  return [...bySequence.values()].sort(
    (first, second) => first.seq - second.seq
  )
}

export function buildTimeline(messages, calls, hasOlder) {
  const firstTime = messages[0] ? Date.parse(messages[0].created_at) : -Infinity
  let latestMessageTime = -Infinity
  const entries = messages.map((message) => {
    latestMessageTime = Math.max(
      latestMessageTime,
      Date.parse(message.created_at)
    )
    return {
      key: `message-${message.seq}`,
      time: message.created_at,
      orderTime: latestMessageTime,
      message
    }
  })
  const seen = new Set()
  for (const call of calls) {
    if (
      seen.has(call.id) ||
      (hasOlder && Date.parse(call.created_at) < firstTime)
    )
      continue
    seen.add(call.id)
    entries.push({
      key: `call-${call.id}`,
      time: call.created_at,
      orderTime: Date.parse(call.created_at),
      call
    })
  }
  return entries.sort((first, second) => first.orderTime - second.orderTime)
}

export const isLiveCall = (call) => ['ringing', 'active'].includes(call?.state)

export function visibleThreadCalls(calls, thread) {
  const cutoff = Date.parse(thread.membership_joined_at)
  return calls.filter(
    (call) =>
      call.thread_id === thread.id &&
      (isLiveCall(call) ||
        !Number.isFinite(cutoff) ||
        Date.parse(call.created_at) >= cutoff)
  )
}

export function callDuration(call) {
  if (!call.connected_at || !call.ended_at) return ''
  const seconds = Math.floor(
    (Date.parse(call.ended_at) - Date.parse(call.connected_at)) / 1000
  )
  if (!Number.isFinite(seconds) || seconds < 0) return ''
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  return [hours && `${hours}h`, minutes && `${minutes}m`, `${seconds % 60}s`]
    .filter(Boolean)
    .join(' ')
}

export function directoryTeams(agents) {
  const teams = new Map()
  for (const agent of agents) {
    for (const team of agent.teams ?? []) {
      if (!teams.has(team.id)) teams.set(team.id, { ...team, memberIDs: [] })
      teams.get(team.id).memberIDs.push(agent.id)
    }
  }
  return [...teams.values()].sort((a, b) => a.name.localeCompare(b.name))
}

export function readTarget(lastFetched, unread, atEnd, visible) {
  return unread && atEnd && visible ? lastFetched : 0
}

export function newClientID() {
  if (globalThis.crypto.randomUUID) return globalThis.crypto.randomUUID()
  const bytes = globalThis.crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 15) | 64
  bytes[8] = (bytes[8] & 63) | 128
  const hex = [...bytes]
    .map((byte) => byte.toString(16).padStart(2, '0'))
    .join('')
  return [
    hex.slice(0, 8),
    hex.slice(8, 12),
    hex.slice(12, 16),
    hex.slice(16, 20),
    hex.slice(20)
  ].join('-')
}
