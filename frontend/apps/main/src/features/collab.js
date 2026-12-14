import { reactive, watch } from 'vue'
import { http } from '@main/api'

export const features = reactive({ chat: false, calls: false, guests: false, unread: 0 })

export function configureCollaboration(config) {
  features.chat = config['collaboration.enabled'] === true
  features.calls = features.chat && config['calls.enabled'] === true
  features.guests = features.calls && config['calls.guests'] === true
}

// Inside ChatsView the thread list already has the authoritative count.
export function monitorUnread(userStore, route) {
  watch(() => userStore.userID, (id, _, cleanup) => {
    features.unread = 0
    if (!features.chat || !id) return
    let generation = 0
    let debounce
    const refresh = async () => {
      if (route.name === 'chats' || document.hidden) return
      const version = ++generation
      try {
        const { data } = await http.get('/api/v1/chats')
        if (version === generation && route.name !== 'chats') {
          features.unread = data.data.reduce((n, thread) => n + thread.unread, 0)
        }
      } catch {
        // Keep the last known count while reconnecting.
      }
    }
    const invalidate = (event) => {
      if (event.detail?.type === 'call.updated') return
      clearTimeout(debounce)
      debounce = setTimeout(refresh, 300)
    }
    const fromView = ({ detail }) => {
      generation++
      features.unread = Number(detail) || 0
    }
    const poll = setInterval(refresh, 30000)
    window.addEventListener('ld:collab', invalidate)
    window.addEventListener('ld:unread', fromView)
    document.addEventListener('visibilitychange', refresh)
    void refresh()
    cleanup(() => {
      generation++
      clearInterval(poll)
      clearTimeout(debounce)
      window.removeEventListener('ld:collab', invalidate)
      window.removeEventListener('ld:unread', fromView)
      document.removeEventListener('visibilitychange', refresh)
    })
  }, { immediate: true })
}

// Strip the one-time fragment before the router and analytics see this URL.
let guestCode = ''
if (typeof location !== 'undefined' && location.pathname === '/guest/call' && location.hash) {
  guestCode = location.hash.slice(1)
  history.replaceState(history.state, '', location.pathname)
}

export function takeGuestCode() {
  const value = guestCode
  guestCode = ''
  return value
}
