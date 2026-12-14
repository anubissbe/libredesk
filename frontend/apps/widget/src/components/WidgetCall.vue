<script setup>
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { http } from '@widget/api'

const props = defineProps({ ticket: { type: String, required: true } })
const endpoint = '/api/v1/widget/chat/conversations/' + props.ticket + '/call'
const status = ref(null)
const busy = ref(false)
const url = ref('')
const error = ref('')
let timer, expiry, version = 0

async function refresh() {
  if (busy.value || document.hidden) return
  const serial = ++version
  try {
    const { data } = await http.get(endpoint)
    if (serial !== version) return
    status.value = data.data
    if (!status.value.active) url.value = ''
  } catch {
    if (serial === version) status.value = null
  }
}

function opened() {
  setTimeout(() => { url.value = '' }, 0)
}

async function act(action) {
  if (busy.value) return
  busy.value = true
  version++
  error.value = ''
  try {
    const { data } = await http.post(endpoint + '/' + action, {})
    if (action === 'handoff') {
      // A user follows a real link so popup blockers and iframe media
      // policies cannot consume the guest's camera or microphone permission.
      url.value = '/guest/call#' + data.data.code
      clearTimeout(expiry)
      expiry = setTimeout(() => { url.value = '' }, 55000)
    }
  } catch {
    error.value = 'Call unavailable. Please try again or send a message.'
  } finally {
    busy.value = false
    void refresh()
  }
}

onMounted(() => {
  void refresh()
  timer = setInterval(refresh, 6000)
  document.addEventListener('visibilitychange', refresh)
})
onBeforeUnmount(() => {
  version++
  clearInterval(timer)
  clearTimeout(expiry)
  document.removeEventListener('visibilitychange', refresh)
})
</script>

<template>
  <div v-if="status" class="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2 text-sm" role="status">
    <template v-if="status.active">
      <span>Support call available</span>
      <a v-if="url" :href="url" target="_blank" rel="noopener noreferrer" data-testid="widget-open-call" class="font-semibold underline" @click="opened">Open call in new tab</a>
      <button v-else type="button" class="font-semibold underline" data-testid="widget-join" :disabled="busy" @click="act('handoff')">Join</button>
      <button type="button" :disabled="busy" @click="act('decline')">Decline</button>
    </template>
    <template v-else-if="status.requested">
      <span>Call requested</span>
      <button type="button" :disabled="busy" @click="act('decline')">Cancel</button>
    </template>
    <button v-else type="button" data-testid="widget-request" class="font-medium underline" :disabled="busy" @click="act('request')">Request a call</button>
    <p v-if="error" role="alert">{{ error }}</p>
  </div>
</template>
