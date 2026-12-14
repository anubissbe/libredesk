<script setup>
import { computed, onMounted, onBeforeUnmount, ref, watch } from 'vue'
import { Phone, Video, MessageSquare, UserPlus } from 'lucide-vue-next'
import { Button } from '@shared-ui/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@shared-ui/components/ui/popover'
import { useUserStore } from '@main/stores/user'
import { http } from '@main/api'
import { useCalls } from './calls/useCalls.js'

const props = defineProps({ ticket: { type: String, required: true }, canCall: Boolean })
const calls = useCalls()
const user = useUserStore()
const state = ref({})
const open = ref(false)
const busy = ref(false)
const error = ref('')
const invite = ref('')
const copied = ref(false)
const link = ref(null)
const root = '/api/v1/conversations/' + props.ticket
const host = computed(() => state.value.call_id && state.value.host_id === user.userID)
const canAdmit = computed(() => host.value && state.value.waiting)
let interval, expiry, generation = 0

async function refresh(event) {
  if (event?.detail?.type === 'chat.updated' || !props.canCall || document.hidden) return
  const serial = ++generation
  try {
    const { data } = await http.get(root + '/call-status', { abortOnRoute: true })
    if (serial !== generation) return
    if (data.data.call_id !== state.value.call_id) invite.value = ''
    state.value = data.data
    if (!host.value) invite.value = ''
  } catch {
    if (serial === generation) state.value = {}
  }
}

async function action(name) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    if (name === 'decline') {
      await http.post(root + '/call-decline', {})
    } else {
      const { data } = await http.post('/api/v1/calls/' + state.value.call_id + '/' + name, {
        request_id: state.value.waiting
      })
      if (name === 'invites') {
        invite.value = location.origin + '/guest/call#' + data.data.code
        copied.value = false
        clearTimeout(expiry)
        expiry = setTimeout(() => { invite.value = '' }, 120000)
      }
    }
  } catch {
    error.value = 'Could not update this call. Check whether the invitation is still open.'
  } finally {
    busy.value = false
    void refresh()
  }
}

async function copy() {
  try {
    await navigator.clipboard.writeText(invite.value)
    copied.value = true
  } catch {
    link.value?.select()
  }
}

function start(mode) {
  open.value = false
  if (calls.current?.id && calls.current.id === state.value.call_id) calls.compact = false
  else calls.startTicket(props.ticket, mode)
}

watch(open, (shown) => {
  if (shown) void refresh()
  else invite.value = ''
})
watch(() => calls.current?.id, () => { void refresh() })
onMounted(() => {
  window.addEventListener('ld:collab', refresh)
  document.addEventListener('visibilitychange', refresh)
  interval = setInterval(refresh, 5000)
  void refresh()
})
onBeforeUnmount(() => {
  generation++
  clearInterval(interval)
  clearTimeout(expiry)
  window.removeEventListener('ld:collab', refresh)
  document.removeEventListener('visibilitychange', refresh)
})
</script>

<template>
  <Popover v-model:open="open">
    <PopoverTrigger as-child>
      <Button
        type="button" class="relative" variant="ghost" size="icon" data-testid="ticket-call-menu"
        :aria-label="canAdmit ? 'A guest is waiting' : state.requested ? 'Customer requested a call' : 'Call options'"
      >
        <Phone class="size-4" />
        <span v-if="canAdmit || state.requested || state.call_id" class="absolute top-1 right-1 size-2 rounded-full bg-emerald-500" />
      </Button>
    </PopoverTrigger>
    <PopoverContent align="end" class="z-[80] w-80 max-w-[95vw] space-y-3 text-sm">
      <template v-if="canCall">
        <p class="font-semibold">{{ state.requested ? 'Customer requested a call' : 'Customer call' }}</p>
        <template v-if="state.call_id">
          <Button type="button" class="w-full" @click="start(state.mode)">
            {{ calls.current?.id === state.call_id ? 'Show call' : 'Join customer call' }}
          </Button>
          <div v-if="canAdmit" class="space-y-2 rounded-md border p-3" role="status">
            <p>A guest is waiting. Confirm the code with the customer before admitting them.</p>
            <strong class="font-mono tracking-widest">{{ state.waiting.slice(0, 6) }}</strong>
            <div class="flex gap-2">
              <Button size="sm" :disabled="busy" data-testid="ticket-admit" @click="action('admit')">Admit</Button>
              <Button size="sm" variant="outline" :disabled="busy" @click="action('refuse')">Decline</Button>
            </div>
          </div>
          <template v-if="host">
            <Button class="w-full" variant="outline" :disabled="busy" data-testid="ticket-invite" @click="action('invites')">
              <UserPlus class="size-4" /> Create guest link
            </Button>
            <div v-if="invite" class="space-y-2">
              <p>Share privately. Single use, valid for up to two minutes while the call is open.</p>
              <input ref="link" data-testid="ticket-invite-url" aria-label="Guest link" class="w-full rounded-md border bg-background p-2" readonly :value="invite" @focus="$event.target.select()" />
              <Button size="sm" variant="outline" @click="copy">{{ copied ? 'Copied' : 'Copy link' }}</Button>
            </div>
          </template>
        </template>
        <div v-else class="flex flex-wrap gap-2">
          <Button variant="outline" data-testid="ticket-call-audio" @click="start('audio')"><Phone class="size-4" /> Audio</Button>
          <Button variant="outline" data-testid="ticket-call-video" @click="start('video')"><Video class="size-4" /> Video</Button>
          <Button v-if="state.requested" variant="ghost" :disabled="busy" @click="action('decline')">Decline</Button>
        </div>
        <p v-if="error" role="alert" class="text-destructive">{{ error }}</p>
        <hr />
      </template>
      <RouterLink :to="{ name: 'chats' }" class="flex items-center gap-2 font-medium" @click="open = false">
        <MessageSquare class="size-4" /> Talk to a colleague
      </RouterLink>
      <p class="text-xs text-muted-foreground">Choose a private chat or group. No customer information is shared.</p>
    </PopoverContent>
  </Popover>
</template>
