import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { http } from '@main/api'
import {
  chatError,
  hasLostAccess,
  mergeMessages,
  PAGE_SIZE,
  readTarget
} from './chatState.js'

const CHATS = '/api/v1/chats'
const POLL_INTERVAL = 15_000
const PRESENCE_INTERVAL = 60_000
const INVALIDATION_DELAY = 75
const data = (response) => response.data.data
const endpoint = (id, suffix) => `${CHATS}/${encodeURIComponent(id)}/${suffix}`
const isVisible = () => document.visibilityState === 'visible'

export function useChats(threadID, atEnd) {
  const threads = ref([])
  const listLoading = ref(true)
  const listError = ref('')
  const detail = ref(null)
  const agents = ref([])
  const thread = computed(() =>
    threads.value.find(({ id }) => id === threadID.value)
  )
  const session = new AbortController()
  const membershipKey = computed(() =>
    thread.value ? `${thread.value.id}:${thread.value.membership_id ?? ''}` : ''
  )
  let selected
  let pendingAgents
  let agentsFetchedAt = 0
  let pendingList
  let dirtyList
  let timer
  let invalidationTimer
  let refreshSelected = false

  function refreshThreads() {
    dirtyList = true
    if (pendingList) return pendingList
    pendingList = (async () => {
      do {
        dirtyList = false
        try {
          threads.value =
            data(await http.get(CHATS, { signal: session.signal })) ?? []
          listError.value = ''
        } catch (error) {
          if (session.signal.aborted) return
          if (hasLostAccess(error)) threads.value = []
          listError.value = chatError(error, 'Could not load chats.')
        } finally {
          listLoading.value = false
        }
      } while (dirtyList && !session.signal.aborted)
    })().finally(() => {
      pendingList = null
    })
    return pendingList
  }

  function resetDetail(id) {
    const view = {
      messages: [],
      loading: true,
      loadingOlder: false,
      hasOlder: false,
      error: '',
      olderError: '',
      fetchedThrough: 0
    }
    detail.value = view
    return {
      id,
      view: detail.value,
      controller: new AbortController(),
      fetchedInitial: false,
      pending: null,
      dirty: false,
      reading: false,
      readThrough: 0
    }
  }

  async function fetchMessages(selection, params) {
    const { id, controller } = selection
    return (
      data(
        await http.get(endpoint(id, 'messages'), {
          params,
          signal: controller.signal
        })
      ) ?? []
    )
  }

  function refreshMessages() {
    const entry = selected
    if (!entry || entry.controller.signal.aborted) return
    entry.dirty = true
    if (entry.pending) return entry.pending
    entry.pending = (async () => {
      const { view } = entry
      try {
        do {
          entry.dirty = false
          const previousCursor = view.fetchedThrough
          const page = await fetchMessages(
            entry,
            entry.fetchedInitial ? { after_seq: previousCursor } : undefined
          )
          if (entry !== selected) return
          view.messages = mergeMessages(view.messages, page)
          view.fetchedThrough = page.at(-1)?.seq ?? view.fetchedThrough
          if (!entry.fetchedInitial) {
            view.hasOlder = page.length === PAGE_SIZE
            entry.fetchedInitial = true
          } else if (page.length === PAGE_SIZE) {
            if (!previousCursor) view.hasOlder = true
            entry.dirty = true
          }
          view.loading = false
          view.error = ''
        } while (entry.dirty)
      } catch (error) {
        if (entry !== selected) return
        view.loading = false
        view.error = chatError(error, 'Could not load messages.')
        if (hasLostAccess(error)) revokeSelection(entry.id)
      }
    })().finally(() => {
      entry.pending = null
    })
    return entry.pending
  }

  async function loadOlder() {
    const entry = selected
    const { view } = entry ?? {}
    if (!view?.hasOlder || view.loadingOlder) return
    view.loadingOlder = true
    view.olderError = ''
    try {
      const page = await fetchMessages(entry, {
        before_seq: view.messages[0].seq
      })
      if (entry !== selected) return
      view.messages = mergeMessages(view.messages, page)
      view.hasOlder = page.length === PAGE_SIZE
    } catch (error) {
      if (entry !== selected) return
      view.olderError = chatError(error, 'Could not load older messages.')
      if (hasLostAccess(error)) revokeSelection(entry.id)
    } finally {
      view.loadingOlder = false
    }
  }

  function revokeSelection(id) {
    threads.value = threads.value.filter((thread) => thread.id !== id)
    void refreshThreads()
  }

  async function markRead() {
    const entry = selected
    if (!entry || entry.reading) return
    const seq = readTarget(
      entry.view.fetchedThrough,
      thread.value?.unread,
      atEnd.value,
      isVisible()
    )
    if (seq <= entry.readThrough) return
    entry.reading = true
    try {
      await http.post(
        endpoint(entry.id, 'read'),
        { seq },
        { signal: entry.controller.signal }
      )
      entry.readThrough = seq
      void refreshThreads()
    } catch (error) {
      if (entry === selected && hasLostAccess(error)) revokeSelection(entry.id)
    } finally {
      entry.reading = false
      if (entry === selected && seq < entry.view.fetchedThrough) void markRead()
    }
  }

  async function send(id, text, clientID) {
    const entry = selected
    const response = await http.post(
      endpoint(id, 'messages'),
      {
        text,
        client_msg_id: clientID
      },
      { signal: session.signal }
    )
    if (entry === selected && entry?.id === id) {
      entry.view.messages = mergeMessages(entry.view.messages, [data(response)])
      void refreshMessages()
    }
    void refreshThreads()
  }

  async function create(payload) {
    const created = data(
      await http.post(CHATS, payload, { signal: session.signal })
    )
    threads.value = [
      created,
      ...threads.value.filter((item) => item.id !== created.id)
    ]
    void refreshThreads()
    return created
  }

  async function manage(id, payload) {
    await http.post(endpoint(id, 'manage'), payload, { signal: session.signal })
    if (payload.action === 'leave') {
      threads.value = threads.value.filter((item) => item.id !== id)
    }
    await refreshThreads()
  }

  function getAgents() {
    if (pendingAgents) return pendingAgents
    pendingAgents = http
      .get(`${CHATS}/agents`, { signal: session.signal })
      .then((response) => {
        agents.value = data(response) ?? []
        agentsFetchedAt = Date.now()
        return agents.value
      })
      .finally(() => {
        pendingAgents = null
      })
    return pendingAgents
  }

  function refreshPresence() {
    if (
      thread.value?.kind !== 'direct' ||
      Date.now() - agentsFetchedAt < PRESENCE_INTERVAL
    )
      return
    void getAgents().catch(() => {
      /* Presence is supplementary to the loaded chat. */
    })
  }

  watch(
    membershipKey,
    () => {
      const id = thread.value?.id
      selected?.controller.abort()
      selected = id ? resetDetail(id) : null
      if (!id) detail.value = null
      void refreshMessages()
      refreshPresence()
    },
    { flush: 'sync' }
  )

  watch(
    [() => thread.value?.unread, () => detail.value?.fetchedThrough, atEnd],
    markRead,
    { flush: 'post' }
  )

  function recover() {
    if (!isVisible()) return
    void refreshThreads()
    void refreshMessages()
    void markRead()
    refreshPresence()
  }

  function onUpdate({ detail: update }) {
    if (update && update.type !== 'chat.updated' && update.type !== 'reconnect')
      return
    refreshSelected ||=
      !update?.thread_id || update.thread_id === threadID.value
    if (invalidationTimer) return
    invalidationTimer = window.setTimeout(() => {
      invalidationTimer = null
      void refreshThreads()
      if (refreshSelected) void refreshMessages()
      refreshSelected = false
    }, INVALIDATION_DELAY)
  }

  onMounted(() => {
    recover()
    timer = window.setInterval(recover, POLL_INTERVAL)
    window.addEventListener('ld:collab', onUpdate)
    document.addEventListener('visibilitychange', recover)
  })

  onUnmounted(() => {
    selected?.controller.abort()
    selected = null
    session.abort()
    window.clearInterval(timer)
    window.clearTimeout(invalidationTimer)
    window.removeEventListener('ld:collab', onUpdate)
    document.removeEventListener('visibilitychange', recover)
  })

  return {
    detail,
    thread,
    threads,
    agents,
    membershipKey,
    listLoading,
    listError,
    refreshMessages,
    refreshThreads,
    loadOlder,
    send,
    create,
    manage,
    getAgents
  }
}
