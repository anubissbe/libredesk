<script setup>
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { Button } from '@shared-ui/components/ui/button'
import { http } from '@main/api'
import { features, takeGuestCode } from './collab.js'
import { useCalls } from './calls/useCalls.js'
import CallDock from './calls/CallDock.vue'

const calls = useCalls()
let code = takeGuestCode()
let receipt = ''
let timer
let closed = false
const challenge = ref('')
const mic = ref(true)
const camera = ref(false)
const phase = ref(features.guests && code ? 'ready' : 'expired')

function leave() {
  clearTimeout(timer)
  if (receipt) {
    const body = JSON.stringify({ code: receipt })
    receipt = ''
    void fetch('/api/v1/guest/calls/leave', {
      method: 'POST', credentials: 'omit', headers: { 'Content-Type': 'application/json' }, body, keepalive: true
    }).catch(() => {})
  }
  if (phase.value !== 'expired') phase.value = 'ended'
}

async function enter(action) {
  if (closed) return
  if (action === 'enter') {
    if (phase.value !== 'ready') return
    phase.value = 'connecting'
  }
  try {
    const response = await http.post('/api/v1/guest/calls/' + action, { code })
    const data = response.data.data
    if (data.waiting) {
      if (closed) return
      if (data.code) code = data.code
      if (data.challenge) challenge.value = data.challenge
      phase.value = 'waiting'
      timer = setTimeout(() => enter('poll'), 2000)
      return
    }
    receipt = data.receipt
    code = ''
    if (closed) return leave()
    phase.value = 'connecting'
    const ok = await calls.connectGuest(data.call, data, { microphone: mic.value, camera: camera.value })
    if (!ok || closed) return leave()
    phase.value = 'joined'
  } catch {
    leave()
    phase.value = 'expired'
  }
}

function stop() {
  closed = true
  code = ''
  leave()
  calls.disconnectGuest()
}

onMounted(() => {
  window.addEventListener('ld:guest-left', leave)
  window.addEventListener('pagehide', stop)
})
onBeforeUnmount(() => {
  window.removeEventListener('ld:guest-left', leave)
  window.removeEventListener('pagehide', stop)
  stop()
})
</script>

<template>
  <main class="flex min-h-dvh items-center justify-center bg-muted p-5 text-foreground">
    <article v-if="phase !== 'joined'" class="w-full max-w-sm space-y-4 rounded-xl border bg-card p-6 shadow-sm">
      <h1 class="text-xl font-semibold">Support call</h1>
      <template v-if="phase === 'ready'">
        <p>Choose your devices. You can change them during the call.</p>
        <label class="flex items-center gap-2"><input v-model="mic" type="checkbox" /> Microphone</label>
        <label class="flex items-center gap-2"><input v-model="camera" data-testid="guest-camera" type="checkbox" /> Camera</label>
        <Button data-testid="guest-join" class="w-full" @click="enter('enter')">Join call</Button>
      </template>
      <div v-else-if="phase === 'waiting'" data-testid="guest-waiting" role="status">
        <p>Waiting for the host. Tell them this code to confirm your invitation.</p>
        <strong class="my-4 block text-center font-mono text-2xl tracking-widest">{{ challenge }}</strong>
        <Button variant="outline" @click="stop">Cancel</Button>
      </div>
      <p v-else-if="phase === 'connecting'" role="status">Connecting…</p>
      <p v-else-if="phase === 'ended'" role="status">You have left the call. You can close this tab.</p>
      <p v-else role="alert">This invitation is unavailable. Ask the host for a new link.</p>
    </article>
    <CallDock guest />
  </main>
</template>
