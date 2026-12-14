<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  AudioLines, Grid2X2, Maximize2, Mic, MicOff, Minimize2, MonitorUp, Phone,
  PhoneOff, Pin, Settings2, UserRound, Video, VideoOff, Volume2, X
} from 'lucide-vue-next'
import { Button } from '@shared-ui/components/ui/button'
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle
} from '@shared-ui/components/ui/dialog'
import { playNotificationSound } from '@shared-ui/composables/useNotificationSound'
import { useUserStore } from '@main/stores/user'
import CallDevices from './CallDevices.vue'
import CallMedia from './CallMedia.vue'
import { callTitle } from './callDetails.js'
import { useCalls } from './useCalls.js'

const props = defineProps({ guest: Boolean })
const calls = useCalls()
const user = props.guest ? null : useUserStore()
const layout = ref('auto')
const pinned = ref('')
const showDevices = ref(false)
const confirmEnd = ref(false)
const sounded = new Set()
let stopActorWatch

const remoteAudio = computed(() =>
  calls.participants.flatMap(({ id, audioTracks }) =>
    audioTracks.map((track) => ({ id: `${id}:${track.source}`, track })))
)
const focused = computed(() => {
  if (layout.value === 'gallery') return null
  const pinnedPerson = calls.participants.find(({ id }) => id === pinned.value)
  if (pinnedPerson) return { ...pinnedPerson, track: pinnedPerson.cameraTrack }
  const screen = calls.share
  if (screen?.screenTrack) return { ...screen, presenting: true, track: screen.screenTrack }
  if (layout.value !== 'speaker') return null
  const preferred = calls.participants.find(({ id }) => id === calls.speakers[0]) ??
    calls.participants.find(({ local }) => !local) ?? calls.local
  return preferred && { ...preferred, track: preferred.cameraTrack }
})
const scrollingGrid = computed(() => !!focused.value)
const layoutLabel = computed(() => {
  if (focused.value) return 'Show gallery'
  if (calls.share?.screenTrack) return 'Show shared screen'
  return 'Focus active speaker'
})
const columns = computed(() => {
  const size = calls.participants.length
  if (size <= 1) return 1
  if (size <= 4) return 2
  if (size <= 9) return 3
  if (size <= 16) return 4
  return 5
})

watch(() => calls.current?.id, () => {
  layout.value = 'auto'
  pinned.value = ''
  showDevices.value = false
  confirmEnd.value = false
})

watch(() => calls.incoming, (call) => {
  if (!call || call.kind === 'group' || sounded.has(call.id)) return
  sounded.add(call.id)
  playNotificationSound()
})

onMounted(() => {
  navigator.mediaDevices?.addEventListener?.('devicechange', calls.loadDevices)
  if (user) stopActorWatch = watch(() => user.userID, calls.monitor, { immediate: true })
})

onBeforeUnmount(() => {
  navigator.mediaDevices?.removeEventListener?.('devicechange', calls.loadDevices)
  stopActorWatch?.()
  if (props.guest) calls.disconnectGuest()
  else if (user) calls.stopMonitoring()
})

function changePreview() {
  if (calls.previewStream || calls.previewPending) void calls.preview()
}

function closePrejoin() {
  if (calls.joining && calls.current) void calls.leave()
  else if (!calls.joining) calls.cancelPrejoin()
}

function pin(person) {
  pinned.value = person.id
  layout.value = 'speaker'
}

function setLayout() {
  if (focused.value) layout.value = 'gallery'
  else layout.value = 'speaker'
  pinned.value = ''
}
</script>

<template>
  <Teleport to="body">
    <!-- Audio stays attached while the video surface is compact or the route changes. -->
    <div v-if="calls.current" aria-hidden="true">
      <CallMedia v-for="{ id, track } in remoteAudio" :key="id" :track="track" audio />
    </div>

    <section
      v-if="!guest && calls.incoming"
      class="call-incoming fixed bottom-4 right-4 z-[60] grid w-[min(24rem,calc(100vw-2rem))] gap-3 rounded-xl border border-border bg-popover p-4 text-popover-foreground shadow-lg"
      data-testid="call-incoming"
      aria-label="Incoming call"
    >
      <div class="flex items-start gap-3">
        <div class="rounded-full bg-primary/10 p-2 text-primary">
          <component :is="calls.incoming.mode === 'video' ? Video : Phone" class="size-4" aria-hidden="true" />
        </div>
        <div class="min-w-0" role="status">
          <p class="ui-subheading">Incoming {{ calls.incoming.mode }} call</p>
          <p class="truncate text-sm text-muted-foreground">{{ calls.incoming.host_name }} · {{ callTitle(calls.incoming) }}</p>
        </div>
      </div>
      <div class="flex justify-end gap-2">
        <Button type="button" variant="outline" size="sm" data-testid="call-decline" @click="calls.decline(calls.incoming)">Decline</Button>
        <Button type="button" size="sm" data-testid="call-accept" @click="calls.join(calls.incoming)">Join</Button>
      </div>
    </section>

    <section
      v-if="calls.current"
      :class="[guest ? 'dock-guest' : 'dock-floating', calls.compact ? 'dock-compact' : 'dock-expanded']"
      class="call-dock z-[60] flex flex-col overflow-hidden rounded-xl border border-border bg-card text-card-foreground shadow-lg"
      data-testid="call-dock"
      :data-state="calls.phase"
      :data-compact="calls.compact"
      aria-label="Call controls"
    >
      <header class="flex shrink-0 items-center gap-3 border-b border-border px-3 py-2 sm:px-4">
        <component :is="calls.current.mode === 'video' ? Video : Phone" class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <div class="min-w-0 flex-1">
          <h2 class="ui-heading truncate">{{ callTitle(calls.current) }}</h2>
          <p class="text-xs text-muted-foreground" role="status">
            <template v-if="calls.phase === 'reconnecting'">Reconnecting…</template>
            <template v-else-if="calls.phase === 'connecting'">Connecting…</template>
            <template v-else-if="calls.participants.length === 1">Waiting for others to join</template>
            <template v-else>{{ calls.participants.length }} participants</template>
          </p>
        </div>
        <Button
          v-if="!calls.compact && calls.participants.length"
          type="button"
          variant="ghost"
          size="icon"
          data-testid="call-layout"
          :title="layoutLabel"
          :aria-label="layoutLabel"
          @click="setLayout"
        >
          <component :is="focused ? Grid2X2 : Maximize2" class="size-4" aria-hidden="true" />
        </Button>
        <Button
          v-if="!guest"
          type="button"
          variant="ghost"
          size="icon"
          data-testid="call-compact"
          :title="calls.compact ? 'Expand call' : 'Minimize call'"
          :aria-label="calls.compact ? 'Expand call' : 'Minimize call'"
          @click="calls.compact = !calls.compact"
        >
          <component :is="calls.compact ? Maximize2 : Minimize2" class="size-4" aria-hidden="true" />
        </Button>
      </header>

      <div v-if="!calls.compact" class="flex min-h-0 flex-1 flex-col gap-2 overflow-auto bg-muted/50 p-2 sm:p-3">
        <figure
          v-if="focused"
          class="focus-video relative grid min-h-28 flex-1 place-items-center overflow-hidden rounded-lg bg-neutral-900 text-white"
          data-testid="call-focused"
        >
          <CallMedia v-if="focused.track" :track="focused.track" class="absolute inset-0 size-full object-contain" />
          <UserRound v-else class="size-10 text-neutral-300" aria-hidden="true" />
          <figcaption class="absolute bottom-2 left-2 max-w-[90%] truncate rounded bg-black/70 px-2 py-1 text-xs">
            {{ focused.name }}{{ focused.presenting ? ' is sharing their screen' : '' }}
          </figcaption>
        </figure>

        <div
          v-if="calls.participants.length"
          class="call-grid grid gap-2"
          :class="{ 'call-strip': scrollingGrid }"
          :style="{ '--call-cols': columns }"
          data-testid="call-grid"
        >
          <article
            v-for="person in calls.participants"
            :key="person.id"
            class="call-tile relative grid min-w-0 place-items-center overflow-hidden rounded-lg bg-neutral-900 text-white"
            :class="{ 'call-speaking': calls.speakers.includes(person.id) }"
            :data-local="person.local"
            data-testid="call-participant"
          >
            <CallMedia v-if="person.cameraTrack" :track="person.cameraTrack" class="absolute inset-0 size-full object-cover" />
            <span v-else class="participant-initial grid size-8 place-items-center rounded-full bg-white/15 font-medium sm:size-10" aria-hidden="true">
              {{ person.name.trim().charAt(0).toUpperCase() || '•' }}
            </span>
            <div class="absolute inset-x-0 bottom-0 flex min-w-0 items-center gap-1 bg-black/65 px-2 py-1.5 text-xs">
              <MicOff v-if="!person.microphone" class="size-3 shrink-0" aria-label="Muted" />
              <span class="min-w-0 flex-1 truncate" :title="person.name">{{ person.name }}{{ person.local && person.name !== 'You' ? ' (you)' : '' }}</span>
              <button
                type="button"
                class="grid size-6 shrink-0 place-items-center rounded hover:bg-white/20 focus-visible:outline focus-visible:outline-white"
                :aria-label="'Focus ' + person.name"
                :title="'Focus ' + person.name"
                @click="pin(person)"
              >
                <Pin class="size-3" aria-hidden="true" />
              </button>
            </div>
          </article>
        </div>
        <p v-else class="m-auto p-4 text-sm text-muted-foreground">Connecting to the media room…</p>
      </div>

      <p v-if="calls.mediaError || calls.notice" class="max-h-20 shrink-0 overflow-auto px-3 pt-2 text-sm text-destructive" role="alert">
        {{ calls.mediaError || calls.notice }}
      </p>
      <div v-if="showDevices && !calls.compact" class="shrink-0 border-t border-border p-3">
        <CallDevices in-call />
      </div>
      <footer class="flex shrink-0 flex-wrap items-center justify-center gap-2 border-t border-border p-2 sm:px-3">
        <Button v-if="calls.audioBlocked" type="button" size="sm" data-testid="call-enable-audio" @click="calls.enableAudio">
          <Volume2 class="size-4" aria-hidden="true" /> Enable audio
        </Button>
        <Button
          type="button"
          size="icon"
          :variant="calls.local?.microphone ? 'secondary' : 'outline'"
          :aria-pressed="!!calls.local?.microphone"
          :aria-label="calls.local?.microphone ? 'Mute microphone' : 'Unmute microphone'"
          :title="calls.local?.microphone ? 'Mute microphone' : 'Unmute microphone'"
          :disabled="calls.phase !== 'connected' || !!calls.mediaPending.microphone"
          data-testid="call-microphone"
          @click="calls.updateMedia('microphone', !calls.local?.microphone)"
        >
          <component :is="calls.local?.microphone ? Mic : MicOff" class="size-4" aria-hidden="true" />
        </Button>
        <Button
          type="button"
          size="icon"
          :variant="calls.local?.camera ? 'secondary' : 'outline'"
          :aria-pressed="!!calls.local?.camera"
          :aria-label="calls.local?.camera ? 'Turn camera off' : 'Turn camera on'"
          :title="calls.local?.camera ? 'Turn camera off' : 'Turn camera on'"
          :disabled="calls.phase !== 'connected' || !!calls.mediaPending.camera"
          data-testid="call-camera"
          @click="calls.updateMedia('camera', !calls.local?.camera)"
        >
          <component :is="calls.local?.camera ? Video : VideoOff" class="size-4" aria-hidden="true" />
        </Button>
        <Button
          v-if="!calls.compact"
          type="button"
          size="icon"
          :variant="calls.share?.local ? 'secondary' : 'outline'"
          :aria-pressed="!!calls.share?.local"
          :aria-label="calls.share?.local ? 'Stop sharing screen' : 'Share screen'"
          :title="calls.share && !calls.share.local ? calls.share.name + ' is sharing their screen' : calls.share?.local ? 'Stop sharing screen' : 'Share screen'"
          :disabled="calls.phase !== 'connected' || !!calls.mediaPending.screen || (!!calls.share && !calls.share.local)"
          data-testid="call-screen-share"
          @click="calls.updateMedia('screen', !calls.share?.local)"
        >
          <MonitorUp class="size-4" aria-hidden="true" />
        </Button>
        <Button
          v-if="!calls.compact"
          type="button"
          size="icon"
          variant="ghost"
          :aria-expanded="showDevices"
          aria-label="Audio and video devices"
          title="Audio and video devices"
          :disabled="calls.phase !== 'connected'"
          data-testid="call-device-settings"
          @click="showDevices = !showDevices"
        >
          <Settings2 class="size-4" aria-hidden="true" />
        </Button>
        <Button type="button" size="sm" variant="destructive" :disabled="calls.leaving" data-testid="call-leave" @click="calls.leave">
          <PhoneOff class="size-4" aria-hidden="true" /> Leave
        </Button>
        <Button
          v-if="calls.isHost && !calls.compact"
          type="button"
          size="sm"
          variant="outline"
          :disabled="calls.phase === 'connecting' || calls.leaving"
          data-testid="call-end"
          @click="confirmEnd = true"
        >
          End for everyone
        </Button>
      </footer>
    </section>

    <div
      v-else-if="calls.notice && !calls.prejoin"
      :class="guest ? 'mx-auto my-2 max-w-lg' : 'fixed bottom-4 left-4 z-[60] max-w-[calc(100vw-2rem)]'"
      class="flex items-center gap-2 rounded-lg border border-border bg-popover px-3 py-2 text-sm text-popover-foreground shadow-md"
    >
      <span role="status">{{ calls.notice }}</span>
      <Button type="button" size="icon" variant="ghost" aria-label="Dismiss message" @click="calls.notice = ''">
        <X class="size-4" aria-hidden="true" />
      </Button>
    </div>
  </Teleport>

  <Dialog :open="!!calls.prejoin" @update:open="(open) => { if (!open) closePrejoin() }">
    <DialogContent v-if="calls.prejoin" class="max-h-[90dvh] overflow-y-auto">
      <DialogHeader data-testid="call-prejoin">
        <DialogTitle>{{ calls.prejoin.call ? 'Join ' + callTitle(calls.prejoin.call) : 'Start a ' + calls.prejoin.mode + ' call' }}</DialogTitle>
        <DialogDescription>Choose your devices before joining.</DialogDescription>
      </DialogHeader>
      <div v-if="calls.previewStream" class="overflow-hidden rounded-lg bg-muted" data-testid="call-device-preview">
        <video
          v-if="calls.previewStream.getVideoTracks().length"
          :srcObject="calls.previewStream"
          class="aspect-video max-h-48 w-full object-contain"
          muted
          autoplay
          playsinline
          aria-label="Camera preview"
        />
        <p v-if="calls.previewStream.getAudioTracks().length" class="flex items-center justify-center gap-2 p-2 text-sm">
          <AudioLines class="size-4" aria-hidden="true" /> Microphone is available
        </p>
      </div>
      <CallDevices />
      <div class="flex flex-wrap gap-3 text-sm">
        <label class="inline-flex items-center gap-2">
          <input v-model="calls.prejoin.microphone" type="checkbox" :disabled="calls.joining" @change="changePreview" />
          Join with microphone
        </label>
        <label class="inline-flex items-center gap-2">
          <input v-model="calls.prejoin.camera" type="checkbox" :disabled="calls.joining" @change="changePreview" />
          Join with camera
        </label>
      </div>
      <p v-if="calls.mediaError" class="text-sm text-destructive" role="alert">{{ calls.mediaError }}</p>
      <DialogFooter>
        <Button type="button" variant="outline" :disabled="calls.joining && !calls.current" @click="closePrejoin">Cancel</Button>
        <Button
          type="button"
          variant="outline"
          :disabled="calls.joining || calls.previewPending || (!calls.prejoin.microphone && !calls.prejoin.camera)"
          data-testid="call-test-devices"
          @click="calls.preview"
        >
          {{ calls.previewPending ? 'Checking…' : 'Test devices' }}
        </Button>
        <Button type="button" :disabled="calls.joining" data-testid="call-join-confirm" @click="calls.confirmJoin">
          {{ calls.joining ? 'Connecting…' : calls.prejoin.call ? 'Join call' : 'Start call' }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>

  <Dialog v-model:open="confirmEnd">
    <DialogContent>
      <DialogHeader>
        <DialogTitle>End call for everyone?</DialogTitle>
        <DialogDescription>All participants will leave this call.</DialogDescription>
      </DialogHeader>
      <p v-if="calls.notice" class="text-sm text-destructive" role="alert">{{ calls.notice }}</p>
      <DialogFooter>
        <Button type="button" variant="outline" @click="confirmEnd = false">Cancel</Button>
        <Button type="button" variant="destructive" :disabled="calls.leaving" data-testid="call-end-confirm" @click="calls.end">End call</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.dock-floating {
  position: fixed;
  inset-inline-end: 1rem;
  bottom: 1rem;
}

.dock-floating.dock-expanded {
  width: min(67rem, calc(100vw - 5rem));
  height: min(45rem, calc(100dvh - 2rem));
}

.dock-floating.dock-compact {
  width: min(23rem, calc(100vw - 2rem));
}

.dock-guest {
  /* The dock is teleported after the full-height app. Keep guest video in
     the viewport so adaptive streaming can subscribe to incoming tracks. */
  position: fixed;
  inset: 0;
  margin: auto;
  width: min(67rem, calc(100vw - 1.5rem));
  height: min(45rem, calc(100dvh - 1.5rem));
}

.call-grid {
  flex: 1 1 0%;
  grid-template-columns: repeat(min(var(--call-cols), 5), minmax(0, 1fr));
  grid-auto-rows: minmax(4.5rem, 1fr);
}

.call-grid.call-strip {
  flex: 0 0 auto;
  grid-template-columns: none;
  grid-auto-flow: column;
  grid-auto-columns: minmax(7rem, 13%);
  grid-auto-rows: 5.4rem;
  overflow-x: auto;
  padding: 2px 2px 0.25rem;
}

.call-speaking::after {
  position: absolute;
  inset: 0;
  border: 2px solid #34d399;
  border-radius: inherit;
  pointer-events: none;
  content: '';
}

@media (max-width: 640px) {
  .dock-floating.dock-expanded {
    inset-inline: 0.5rem;
    bottom: 0.5rem;
    width: auto;
    height: min(40rem, calc(100dvh - 1rem));
  }

  .call-grid {
    grid-template-columns: repeat(min(var(--call-cols), 2), minmax(0, 1fr));
    grid-auto-rows: minmax(6rem, 1fr);
  }
}
</style>
