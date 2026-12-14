<script setup>
import { computed, onMounted, ref, watch } from 'vue'
import { Button } from '@shared-ui/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle
} from '@shared-ui/components/ui/dialog'
import { Input } from '@shared-ui/components/ui/input'
import { chatError, exceedsLimit, initials, TITLE_LIMIT } from './chatState.js'

const props = defineProps({
  thread: { type: Object, required: true },
  userId: { type: [Number, String], default: null },
  loadAgents: { type: Function, required: true },
  manage: { type: Function, required: true }
})
const emit = defineEmits(['close', 'left'])

const title = ref(props.thread.title)
const titleTooLong = computed(() => exceedsLimit(title.value, TITLE_LIMIT))
const search = ref('')
const directory = ref([])
const directoryError = ref('')
const directoryLoading = ref(false)
const busy = ref(false)
const error = ref('')
const pending = ref(null)
const members = computed(() => props.thread.members ?? [])
const self = (id) => String(id) === String(props.userId)
const isAdmin = computed(() =>
  members.value.some((member) => self(member.id) && member.role === 'admin')
)
const mustPromote = computed(
  () =>
    isAdmin.value &&
    members.value.length > 1 &&
    members.value.filter((member) => member.role === 'admin').length === 1
)
const available = computed(() => {
  const memberIDs = new Set(members.value.map(({ id }) => id))
  const query = search.value.trim().toLocaleLowerCase()
  return directory.value.filter(
    (agent) =>
      !memberIDs.has(agent.id) &&
      !self(agent.id) &&
      agent.name.toLocaleLowerCase().includes(query)
  )
})
const confirmation = computed(() =>
  pending.value?.action === 'leave'
    ? 'Leave this group?'
    : `Remove ${pending.value?.member.name ?? ''} from this group?`
)

watch(
  () => props.thread.title,
  (next, previous) => {
    if (title.value === previous) title.value = next
  }
)

function confirmAction(action, member) {
  pending.value = action ? { action, member } : null
  error.value = ''
}

async function loadAgents() {
  directoryLoading.value = true
  directoryError.value = ''
  try {
    directory.value = (await props.loadAgents()).sort((a, b) =>
      a.name.localeCompare(b.name)
    )
  } catch (cause) {
    directoryError.value = chatError(cause, 'Could not load teammates.')
  } finally {
    directoryLoading.value = false
  }
}

async function update(action, userID, groupTitle) {
  if (busy.value || (action === 'rename' && titleTooLong.value)) return
  busy.value = true
  error.value = ''
  try {
    await props.manage(props.thread.id, {
      action,
      user_id: userID ?? 0,
      title: groupTitle ?? ''
    })
    pending.value = null
    if (action === 'leave') emit('left')
  } catch (cause) {
    error.value = chatError(cause, 'Could not update the group. Try again.')
  } finally {
    busy.value = false
  }
}

onMounted(() => {
  if (isAdmin.value) void loadAgents()
})
</script>

<template>
  <Dialog :open="true" @update:open="!$event && !busy && emit('close')">
    <DialogContent
      class="max-h-[90dvh] w-[calc(100%-1rem)] overflow-y-auto sm:max-w-lg"
    >
      <DialogHeader>
        <DialogTitle>{{
          isAdmin ? 'Manage group' : 'Group members'
        }}</DialogTitle>
        <DialogDescription>{{ thread.title }}</DialogDescription>
      </DialogHeader>

      <template v-if="pending">
        <p class="ui-subheading">{{ confirmation }}</p>
        <p v-if="error" class="text-sm text-destructive" role="alert">
          {{ error }}
        </p>
        <div class="flex justify-end gap-2">
          <Button
            type="button"
            variant="outline"
            :disabled="busy"
            @click="confirmAction()"
            >Cancel</Button
          >
          <Button
            type="button"
            variant="destructive"
            data-testid="chat-confirm"
            :disabled="busy"
            @click="update(pending.action, pending.member?.id)"
          >
            {{ pending.action === 'leave' ? 'Leave group' : 'Remove member' }}
          </Button>
        </div>
      </template>

      <template v-else>
        <form
          v-if="isAdmin"
          class="space-y-1.5"
          @submit.prevent="update('rename', 0, title.trim())"
        >
          <label for="chat-rename-title" class="ui-subheading"
            >Group name</label
          >
          <div class="flex gap-2">
            <Input
              id="chat-rename-title"
              v-model="title"
              data-testid="chat-rename-title"
              :maxlength="TITLE_LIMIT * 2"
              :aria-invalid="titleTooLong || undefined"
              :aria-describedby="titleTooLong ? 'chat-title-limit' : undefined"
              required
            />
            <Button
              type="submit"
              variant="outline"
              data-testid="chat-rename"
              :disabled="
                busy ||
                !title.trim() ||
                titleTooLong ||
                title.trim() === thread.title
              "
              >Rename</Button
            >
          </div>
          <p
            v-if="titleTooLong"
            id="chat-title-limit"
            class="text-xs text-destructive"
          >
            Use {{ TITLE_LIMIT }} characters or fewer.
          </p>
        </form>

        <section aria-labelledby="chat-member-heading">
          <h3 id="chat-member-heading" class="ui-subheading">
            Members ({{ members.length }})
          </h3>
          <ul class="mt-2 max-h-64 divide-y divide-border overflow-y-auto">
            <li
              v-for="member in members"
              :key="member.id"
              class="flex flex-wrap items-center justify-between gap-2 py-2 text-sm"
            >
              <div class="flex min-w-0 flex-1 items-center gap-2">
                <span
                  class="grid size-7 shrink-0 place-items-center rounded-full bg-muted text-xs font-medium"
                  aria-hidden="true"
                >
                  {{ initials(member.name) }}
                </span>
                <span class="min-w-0 break-words">
                  {{ member.name
                  }}<span v-if="self(member.id)" class="text-muted-foreground">
                    (you)</span
                  >
                  <span
                    v-if="member.role === 'admin'"
                    class="block text-xs text-muted-foreground"
                    >Group admin</span
                  >
                </span>
              </div>
              <div
                v-if="isAdmin && !self(member.id)"
                class="flex flex-wrap gap-0.5"
              >
                <Button
                  v-if="member.role !== 'admin'"
                  type="button"
                  size="sm"
                  variant="ghost"
                  :aria-label="`Make ${member.name} an admin`"
                  :data-testid="`chat-promote-${member.id}`"
                  :disabled="busy"
                  @click="update('promote', member.id)"
                  >Make admin</Button
                >
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  class="text-destructive"
                  :aria-label="`Remove ${member.name}`"
                  :data-testid="`chat-remove-${member.id}`"
                  :disabled="busy"
                  @click="confirmAction('remove', member)"
                  >Remove</Button
                >
              </div>
            </li>
          </ul>
        </section>

        <section
          v-if="isAdmin"
          aria-labelledby="chat-add-heading"
          class="space-y-2 border-t border-border pt-3"
        >
          <label
            id="chat-add-heading"
            for="chat-add-search"
            class="ui-subheading"
            >Add teammates</label
          >
          <Input
            id="chat-add-search"
            v-model="search"
            type="search"
            autocomplete="off"
          />
          <p
            v-if="directoryLoading"
            class="text-sm text-muted-foreground"
            role="status"
          >
            Loading teammates…
          </p>
          <p
            v-else-if="directoryError"
            class="text-sm text-destructive"
            role="alert"
          >
            {{ directoryError }}
            <Button type="button" size="sm" variant="link" @click="loadAgents"
              >Retry</Button
            >
          </p>
          <p
            v-else-if="!available.length"
            class="text-sm text-muted-foreground"
          >
            No teammates to add.
          </p>
          <ul v-else class="max-h-36 divide-y divide-border overflow-y-auto">
            <li
              v-for="agent in available"
              :key="agent.id"
              class="flex items-center justify-between gap-2 py-1 text-sm"
            >
              <span class="min-w-0 break-words">{{ agent.name }}</span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                :aria-label="`Add ${agent.name}`"
                :data-testid="`chat-add-${agent.id}`"
                :disabled="busy"
                @click="update('add', agent.id)"
                >Add</Button
              >
            </li>
          </ul>
        </section>

        <p v-if="error" class="text-sm text-destructive" role="alert">
          {{ error }}
        </p>
        <div class="border-t border-border pt-3">
          <Button
            type="button"
            variant="ghost"
            class="text-destructive"
            data-testid="chat-leave"
            :disabled="busy || mustPromote"
            :aria-describedby="mustPromote ? 'chat-leave-hint' : undefined"
            @click="confirmAction('leave')"
            >Leave group</Button
          >
          <p
            v-if="mustPromote"
            id="chat-leave-hint"
            class="mt-1 text-xs text-muted-foreground"
          >
            Make another member an admin before leaving.
          </p>
        </div>
      </template>
    </DialogContent>
  </Dialog>
</template>
