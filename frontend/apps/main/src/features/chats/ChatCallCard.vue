<script setup>
import { computed } from 'vue'
import { Phone, Video } from 'lucide-vue-next'
import { Button } from '@shared-ui/components/ui/button'
import { callDuration, isLiveCall } from './chatState.js'

const props = defineProps({
  call: { type: Object, required: true },
  inCall: Boolean,
  busy: Boolean
})
const emit = defineEmits(['join'])
const duration = computed(() => callDuration(props.call))
const live = computed(() => isLiveCall(props.call))
const capacity = computed(() => props.call.capacity || 20)
const full = computed(() => props.call.count >= capacity.value && !props.inCall)
const names = computed(() =>
  (props.call.participants ?? []).map(({ name }) => name).filter(Boolean)
)
const stateLabel = computed(() => {
  if (full.value && live.value) return 'Call is full'
  if (props.call.state === 'ringing') return 'Ringing'
  if (props.call.state === 'active') return 'In progress'
  if (props.call.state === 'failed') return 'Call failed'
  if (props.call.reason === 'cancelled') return 'Canceled'
  if (props.call.reason === 'declined') return 'Declined'
  if (!props.call.connected_at) return 'Missed call'
  return 'Ended'
})
</script>

<template>
  <article
    class="flex flex-wrap items-start gap-3 rounded-lg border border-border bg-card px-3 py-3 text-sm shadow-sm sm:px-4"
    :data-testid="`chat-call-card-${call.id}`"
  >
    <span
      class="grid size-9 shrink-0 place-items-center rounded-lg bg-muted text-foreground"
      aria-hidden="true"
    >
      <Video v-if="call.mode === 'video'" class="size-4" />
      <Phone v-else class="size-4" />
    </span>
    <div class="min-w-0 flex-1">
      <h3 class="ui-subheading">
        {{ call.mode === 'video' ? 'Video call' : 'Audio call' }}
      </h3>
      <p class="text-xs text-muted-foreground">
        {{ stateLabel }}
        <template v-if="duration"> · {{ duration }}</template>
        <template v-if="live">
          · {{ call.count ?? 0 }}/{{ capacity }} participants</template
        >
      </p>
      <p
        v-if="names.length"
        class="mt-1 break-words text-xs text-muted-foreground"
      >
        {{ names.join(', ') }}
      </p>
    </div>
    <Button
      v-if="live"
      type="button"
      variant="outline"
      size="sm"
      :disabled="busy || full"
      :data-testid="`chat-call-card-join-${call.id}`"
      @click="emit('join', call)"
      >{{ inCall ? 'Open call' : 'Join call' }}</Button
    >
  </article>
</template>
