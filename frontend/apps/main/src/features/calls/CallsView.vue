<script setup>
import { computed, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { ArrowUpRight, Phone, PhoneMissed, Video } from 'lucide-vue-next'
import { Button } from '@shared-ui/components/ui/button'
import { useCalls } from './useCalls.js'
import { callContext, callDuration, callStatus, callTitle, isOpenCall, missedCall } from './callDetails.js'

const calls = useCalls()
const selected = ref('recent')
const categories = [
  { id: 'recent', title: 'Recent' },
  { id: 'missed', title: 'Missed' },
  { id: 'active', title: 'Active' }
]
const formatter = new Intl.DateTimeFormat(undefined, {
  day: 'numeric', month: 'short', year: 'numeric', hour: 'numeric', minute: '2-digit'
})

const visible = computed(() => calls.items.filter((call) => {
  if (selected.value === 'active') return isOpenCall(call)
  if (selected.value === 'missed') return missedCall(call, calls.actor)
  return true
}))

function dateText(value) {
  const date = new Date(value)
  return Number.isFinite(date.getTime()) ? formatter.format(date) : ''
}
</script>

<template>
  <section class="min-h-0 overflow-y-auto p-4 sm:p-6" data-testid="calls-history" aria-label="Call history">
    <div class="mx-auto max-w-4xl">
      <div class="mb-4 flex flex-wrap items-center gap-1 border-b border-border" aria-label="Filter calls">
        <Button
          v-for="category in categories"
          :key="category.id"
          type="button"
          :variant="selected === category.id ? 'secondary' : 'ghost'"
          class="mb-2"
          :aria-pressed="selected === category.id"
          :data-testid="'calls-filter-' + category.id"
          @click="selected = category.id"
        >
          {{ category.title }}
        </Button>
      </div>

      <div v-if="calls.loadError" class="mb-4 flex flex-wrap items-center gap-2 rounded-lg border border-border p-3" role="alert">
        <p class="text-sm text-destructive">{{ calls.loadError }}</p>
        <Button type="button" variant="outline" size="sm" :disabled="calls.loading" @click="calls.refresh">Retry</Button>
      </div>

      <p v-if="!visible.length && !calls.loadError" class="rounded-lg border border-border p-6 text-center text-sm text-muted-foreground" role="status">
        <template v-if="calls.loading">Loading calls…</template>
        <template v-else-if="selected === 'active'">No active calls</template>
        <template v-else-if="selected === 'missed'">No missed calls</template>
        <template v-else>No recent calls</template>
      </p>

      <ul v-if="visible.length" class="divide-y divide-border overflow-hidden rounded-lg border border-border">
        <li
          v-for="call in visible"
          :key="call.id"
          class="flex flex-wrap items-start gap-3 p-3 sm:flex-nowrap sm:items-center sm:px-4"
          data-testid="call-history-row"
          :data-call-id="call.id"
        >
          <div class="rounded-md bg-muted p-2 text-muted-foreground">
            <component :is="missedCall(call, calls.actor) ? PhoneMissed : call.mode === 'video' ? Video : Phone" class="size-4" aria-hidden="true" />
          </div>
          <div class="min-w-[7rem] flex-1">
            <p class="ui-subheading break-words">{{ callTitle(call) }}</p>
            <p class="text-xs text-muted-foreground">
              {{ call.conversation_uuid ? 'Customer' : 'Internal' }} · {{ call.mode === 'video' ? 'Video' : 'Audio' }}
              <template v-if="call.host_name"> · {{ call.host_name }}</template>
            </p>
            <p v-if="call.participants?.length" class="mt-1 break-words text-xs text-muted-foreground">
              {{ call.participants.map(({ name }) => name).join(', ') }}
            </p>
          </div>
          <div class="min-w-[8rem] text-xs sm:text-right">
            <p :class="isOpenCall(call) ? 'font-medium text-foreground' : 'text-muted-foreground'">
              {{ missedCall(call, calls.actor) ? 'Missed' : callStatus(call) }}<template v-if="callDuration(call)"> · {{ callDuration(call) }}</template>
            </p>
            <time :datetime="call.created_at" :title="call.created_at" class="text-muted-foreground">
              {{ dateText(call.created_at) }}
            </time>
          </div>
          <div class="ml-auto flex flex-wrap items-center justify-end gap-2">
            <Button
              v-if="isOpenCall(call)"
              type="button"
              size="sm"
              :disabled="calls.current?.id !== call.id && call.count >= call.capacity"
              data-testid="call-history-join"
              @click="calls.join(call)"
            >
              {{ calls.current?.id === call.id ? 'Open call' : call.count >= call.capacity ? 'Call full' : 'Join' }}
            </Button>
            <RouterLink
              v-if="callContext(call)"
              :to="callContext(call)"
              class="inline-flex items-center gap-1 rounded-md px-2 py-1 text-sm font-medium hover:bg-accent focus-visible:outline focus-visible:outline-ring"
              data-testid="call-history-context"
            >
              {{ call.conversation_uuid ? 'Open ticket' : 'Open chat' }}
              <ArrowUpRight class="size-3.5" aria-hidden="true" />
            </RouterLink>
          </div>
        </li>
      </ul>
    </div>
  </section>
</template>
