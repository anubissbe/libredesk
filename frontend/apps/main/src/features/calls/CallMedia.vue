<script setup>
import { onBeforeUnmount, ref, watch } from 'vue'

const props = defineProps({
  track: { type: Object, required: true },
  audio: Boolean
})

const element = ref(null)
let boundTrack
let boundElement

function detach() {
  boundTrack?.detach(boundElement)
  boundTrack = undefined
  boundElement = undefined
}

watch([element, () => props.track], ([target, track]) => {
  detach()
  if (!target || !track) return
  track.attach(target)
  boundTrack = track
  boundElement = target
}, { flush: 'post' })

onBeforeUnmount(detach)
</script>

<template>
  <audio v-if="audio" ref="element" autoplay data-testid="call-audio" />
  <video v-else ref="element" autoplay playsinline data-testid="call-video" />
</template>
