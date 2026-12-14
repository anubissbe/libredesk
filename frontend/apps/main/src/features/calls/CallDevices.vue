<script setup>
import { computed } from 'vue'
import { useCalls } from './useCalls.js'

const props = defineProps({ inCall: Boolean })
const calls = useCalls()
const fields = computed(() => {
  const inputs = [
    { kind: 'audioinput', label: 'Microphone' },
    { kind: 'videoinput', label: 'Camera' }
  ]
  if (props.inCall && calls.devices.some(({ kind }) => kind === 'audiooutput')) {
    inputs.push({ kind: 'audiooutput', label: 'Speaker' })
  }
  return inputs
})
</script>

<template>
  <div class="grid gap-3 sm:grid-cols-2" data-testid="call-devices">
    <label v-for="{ kind, label } in fields" :key="kind" class="grid min-w-0 gap-1 text-sm">
      {{ label }}
      <select
        class="h-9 w-full min-w-0 rounded-md border border-input bg-background px-2 text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        :data-testid="'call-device-' + kind"
        :value="calls.selections[kind]"
        @change="calls.chooseDevice(kind, $event.target.value)"
      >
        <option value="">System default</option>
        <option
          v-for="(device, index) in calls.devices.filter((device) => device.kind === kind && device.deviceId && device.deviceId !== 'default')"
          :key="device.deviceId"
          :value="device.deviceId"
        >
          {{ device.label || label + ' ' + (index + 1) }}
        </option>
      </select>
    </label>
  </div>
</template>
