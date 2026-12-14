<script setup>
import { computed, onMounted, ref } from 'vue'
import { Search, UsersRound } from 'lucide-vue-next'
import { Button } from '@shared-ui/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle
} from '@shared-ui/components/ui/dialog'
import { Input } from '@shared-ui/components/ui/input'
import {
  availability,
  chatError,
  exceedsLimit,
  directoryTeams,
  initials,
  TITLE_LIMIT
} from './chatState.js'

const props = defineProps({
  kind: { type: String, required: true },
  userId: { type: [Number, String], default: null },
  loadAgents: { type: Function, required: true },
  create: { type: Function, required: true }
})
const emit = defineEmits(['close', 'created'])

const agents = ref([])
const search = ref('')
const title = ref('')
const titleTooLong = computed(() => exceedsLimit(title.value, TITLE_LIMIT))
const groupIDs = ref([])
const directID = ref(null)
const loading = ref(true)
const saving = ref(false)
const directoryError = ref('')
const createError = ref('')
const isGroup = computed(() => props.kind === 'group')
const teams = computed(() => directoryTeams(agents.value))
const memberIDs = computed(() =>
  isGroup.value ? groupIDs.value : [directID.value].filter(Boolean)
)
const matches = computed(() => {
  const query = search.value.trim().toLocaleLowerCase()
  return agents.value.filter((agent) =>
    agent.name.toLocaleLowerCase().includes(query)
  )
})

async function loadAgents() {
  loading.value = true
  directoryError.value = ''
  try {
    agents.value = (await props.loadAgents())
      .filter((agent) => String(agent.id) !== String(props.userId))
      .sort((a, b) => a.name.localeCompare(b.name))
  } catch (error) {
    directoryError.value = chatError(error, 'Could not load teammates.')
  } finally {
    loading.value = false
  }
}

function toggleTeam(team) {
  const ids = new Set(groupIDs.value)
  if (team.memberIDs.every((id) => ids.has(id))) {
    for (const id of team.memberIDs) ids.delete(id)
  } else {
    for (const id of team.memberIDs) ids.add(id)
  }
  groupIDs.value = [...ids]
}

async function submit() {
  if (
    saving.value ||
    !memberIDs.value.length ||
    (isGroup.value && (!title.value.trim() || titleTooLong.value))
  )
    return
  saving.value = true
  createError.value = ''
  try {
    const thread = await props.create({
      kind: props.kind,
      title: isGroup.value ? title.value.trim() : '',
      member_ids: memberIDs.value
    })
    emit('created', thread.id)
  } catch (error) {
    createError.value = chatError(
      error,
      'Could not create the chat. Try again.'
    )
  } finally {
    saving.value = false
  }
}

onMounted(loadAgents)
</script>

<template>
  <Dialog :open="true" @update:open="!$event && !saving && emit('close')">
    <DialogContent
      class="max-h-[90dvh] w-[calc(100%-1rem)] overflow-y-auto sm:max-w-md"
    >
      <DialogHeader>
        <DialogTitle>{{
          isGroup ? 'New group' : 'New private chat'
        }}</DialogTitle>
        <DialogDescription>
          {{
            isGroup
              ? 'Name the group and choose its members.'
              : 'Choose a teammate.'
          }}
        </DialogDescription>
      </DialogHeader>
      <form class="space-y-4" @submit.prevent="submit">
        <div v-if="isGroup" class="space-y-1.5">
          <label for="chat-title" class="ui-subheading">Group name</label>
          <Input
            id="chat-title"
            v-model="title"
            data-testid="chat-title"
            :maxlength="TITLE_LIMIT * 2"
            :aria-invalid="titleTooLong || undefined"
            :aria-describedby="titleTooLong ? 'chat-title-limit' : undefined"
            required
          />
          <p
            v-if="titleTooLong"
            id="chat-title-limit"
            class="text-xs text-destructive"
          >
            Use {{ TITLE_LIMIT }} characters or fewer.
          </p>
        </div>

        <div v-if="isGroup && teams.length" class="space-y-1.5">
          <p class="ui-subheading">Select by team</p>
          <div class="flex flex-wrap gap-1.5">
            <Button
              v-for="team in teams"
              :key="team.id"
              type="button"
              variant="outline"
              size="sm"
              :aria-pressed="
                team.memberIDs.every((id) => memberIDs.includes(id))
              "
              :data-testid="`chat-team-${team.id}`"
              class="max-w-full aria-pressed:bg-accent"
              @click="toggleTeam(team)"
            >
              <UsersRound class="size-4 shrink-0" aria-hidden="true" />
              <span class="truncate">{{ team.name }}</span>
              <span class="text-muted-foreground">{{
                team.memberIDs.length
              }}</span>
            </Button>
          </div>
        </div>

        <div>
          <label for="chat-agent-search" class="ui-subheading"
            >Find teammates</label
          >
          <div class="relative mt-1.5">
            <Search
              class="pointer-events-none absolute left-2.5 top-2.5 size-4 text-muted-foreground"
              aria-hidden="true"
            />
            <Input
              id="chat-agent-search"
              v-model="search"
              class="pl-9"
              type="search"
              autocomplete="off"
            />
          </div>
        </div>

        <div
          v-if="directoryError"
          class="rounded-md border border-destructive/40 p-3 text-sm"
          role="alert"
        >
          {{ directoryError }}
          <Button type="button" variant="link" size="sm" @click="loadAgents"
            >Retry</Button
          >
        </div>
        <p
          v-else-if="loading"
          class="text-sm text-muted-foreground"
          role="status"
        >
          Loading teammates…
        </p>
        <p v-else-if="!matches.length" class="text-sm text-muted-foreground">
          No teammates found.
        </p>
        <fieldset v-else class="max-h-52 space-y-0.5 overflow-y-auto">
          <legend class="sr-only">
            {{ isGroup ? 'Group members' : 'Teammate' }}
          </legend>
          <label
            v-for="agent in matches"
            :key="agent.id"
            class="flex cursor-pointer items-center gap-2 rounded-md p-2 text-sm hover:bg-accent focus-within:bg-accent"
          >
            <input
              v-if="isGroup"
              v-model="groupIDs"
              type="checkbox"
              :value="agent.id"
              :data-testid="`chat-agent-${agent.id}`"
              class="size-4 shrink-0 accent-primary"
            />
            <input
              v-else
              v-model="directID"
              type="radio"
              name="chat-agent"
              :value="agent.id"
              :data-testid="`chat-agent-${agent.id}`"
              class="size-4 shrink-0 accent-primary"
            />
            <span
              class="grid size-7 shrink-0 place-items-center rounded-full bg-muted text-xs font-medium"
              aria-hidden="true"
            >
              {{ initials(agent.name) }}
            </span>
            <span class="min-w-0 flex-1 truncate">{{ agent.name }}</span>
            <span class="shrink-0 text-xs capitalize text-muted-foreground">
              {{ availability(agent.availability_status) }}
            </span>
          </label>
        </fieldset>

        <p v-if="createError" class="text-sm text-destructive" role="alert">
          {{ createError }}
        </p>

        <div class="flex flex-wrap items-center justify-between gap-2">
          <p v-if="isGroup" class="text-xs text-muted-foreground">
            {{ memberIDs.length }} selected
          </p>
          <div class="ml-auto flex gap-2">
            <Button
              type="button"
              variant="outline"
              :disabled="saving"
              @click="emit('close')"
              >Cancel</Button
            >
            <Button
              type="submit"
              data-testid="create-chat"
              :disabled="
                saving ||
                !memberIDs.length ||
                (isGroup && (!title.trim() || titleTooLong))
              "
            >
              {{ saving ? 'Opening…' : isGroup ? 'Create group' : 'Open chat' }}
            </Button>
          </div>
        </div>
      </form>
    </DialogContent>
  </Dialog>
</template>
