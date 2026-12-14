<script setup>
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import {
  ArrowDown,
  ChevronLeft,
  MessageCircle,
  MessageSquarePlus,
  Phone,
  Search,
  Send,
  UsersRound,
  Video
} from 'lucide-vue-next'
import { Button } from '@shared-ui/components/ui/button'
import { Input } from '@shared-ui/components/ui/input'
import { features } from '@main/features/collab.js'
import { useCalls } from '@main/features/calls/useCalls.js'
import { useUserStore } from '@main/stores/user'
import ChatCallCard from './ChatCallCard.vue'
import ManageGroupDialog from './ManageGroupDialog.vue'
import NewChatDialog from './NewChatDialog.vue'
import {
  availability,
  buildTimeline,
  chatError,
  exceedsLimit,
  initials,
  isLiveCall,
  MESSAGE_LIMIT,
  newClientID,
  visibleThreadCalls
} from './chatState.js'
import { useChats } from './useChats.js'

const route = useRoute()
const router = useRouter()
const user = useUserStore()
const calls = useCalls()
const threadID = computed(() =>
  typeof route.params.thread === 'string' ? route.params.thread : ''
)
const atEnd = ref(true)
const chat = useChats(threadID, atEnd)
const { detail, thread, threads, membershipKey, listLoading, listError } = chat

const search = ref('')
const newKind = ref('')
const managing = ref(false)
const timelineElement = ref(null)
const threadTitle = ref(null)
const newEntries = ref(false)
const launchingCall = ref(false)
const drafts = reactive(Object.create(null))
const sendErrors = reactive(Object.create(null))
const sending = reactive(new Set())
const retries = new Map()

const visibleThreads = computed(() => {
  const query = search.value.trim().toLocaleLowerCase()
  return threads.value.filter((item) =>
    item.title.toLocaleLowerCase().includes(query)
  )
})
const peerAvailability = computed(() => {
  if (thread.value?.kind !== 'direct') return ''
  const peer = thread.value.members?.find(
    ({ id }) => String(id) !== String(user.userID)
  )
  return availability(
    chat.agents.value.find(({ id }) => id === peer?.id)?.availability_status
  )
})
const unread = computed(() =>
  threads.value.reduce((sum, item) => sum + item.unread, 0)
)
const messages = computed(() => detail.value?.messages ?? [])
const threadCalls = computed(() =>
  features.calls && thread.value
    ? visibleThreadCalls(calls.items, thread.value)
    : []
)
const activeCall = computed(() => threadCalls.value.find(isLiveCall))
const inCall = (call) => calls.current?.id === call.id
const callBusy = (call) =>
  launchingCall.value ||
  Boolean(calls.prejoin || (calls.current && (!call || !inCall(call))))
const draft = computed({
  get: () => drafts[threadID.value] ?? '',
  set: (value) => {
    drafts[threadID.value] = value
  }
})

const dayFormat = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' })
const timeFormat = new Intl.DateTimeFormat(undefined, { timeStyle: 'short' })
const shortDayFormat = new Intl.DateTimeFormat(undefined, {
  month: 'short',
  day: 'numeric'
})
const fullFormat = new Intl.DateTimeFormat(undefined, {
  dateStyle: 'medium',
  timeStyle: 'medium'
})
const formatTimestamp = (value, formatter) =>
  value && Number.isFinite(Date.parse(value))
    ? formatter.format(new Date(value))
    : ''
const threadTimestamp = (value) =>
  formatTimestamp(
    value,
    new Date(value).toDateString() === new Date().toDateString()
      ? timeFormat
      : shortDayFormat
  )
const messageTooLong = computed(() => exceedsLimit(draft.value, MESSAGE_LIMIT))
const timeline = computed(() => {
  let previousDay = ''
  return buildTimeline(
    messages.value,
    threadCalls.value,
    detail.value?.hasOlder
  ).map((entry) => {
    const day = formatTimestamp(entry.time, dayFormat)
    const item = { ...entry, day: day !== previousDay ? day : '' }
    previousDay = day
    return item
  })
})

function syncAtEnd() {
  const el = timelineElement.value
  atEnd.value = !el || el.scrollHeight - el.scrollTop - el.clientHeight < 48
  if (atEnd.value) newEntries.value = false
}

async function goToEnd() {
  await nextTick()
  const el = timelineElement.value
  if (el) el.scrollTop = el.scrollHeight
  syncAtEnd()
}

async function loadOlder() {
  const el = timelineElement.value
  if (!el) return
  const anchor = [...el.querySelectorAll('[data-entry]')].find(
    (row) =>
      row.getBoundingClientRect().bottom >= el.getBoundingClientRect().top
  )
  const originalTop = anchor?.getBoundingClientRect().top
  await chat.loadOlder()
  await nextTick()
  if (el === timelineElement.value && anchor?.isConnected) {
    el.scrollTop += anchor.getBoundingClientRect().top - originalTop
    syncAtEnd()
  }
}

async function openThread(id) {
  newKind.value = ''
  managing.value = false
  await router.push({ name: 'chats', params: { thread: id } })
}

async function sendMessage() {
  const id = thread.value?.id
  const text = draft.value.trim()
  if (!id || !text || messageTooLong.value || sending.has(id)) return
  const retry = retries.get(id)
  const previousMembership = thread.value.membership_id
  const isSameMembership = () =>
    threads.value.some(
      (item) => item.id === id && item.membership_id === previousMembership
    )
  const clientID = retry?.text === text ? retry.clientID : newClientID()
  retries.set(id, { text, clientID })
  sending.add(id)
  sendErrors[id] = ''
  try {
    await chat.send(id, text, clientID)
    if (!isSameMembership()) return
    if (drafts[id]?.trim() === text) delete drafts[id]
    retries.delete(id)
    if (threadID.value === id) await goToEnd()
  } catch (error) {
    if (isSameMembership())
      sendErrors[id] = chatError(
        error,
        'Could not send your message. Try again.'
      )
  } finally {
    sending.delete(id)
  }
}

function onComposerKeydown(event) {
  if (
    event.key !== 'Enter' ||
    event.shiftKey ||
    event.isComposing ||
    event.keyCode === 229
  )
    return
  event.preventDefault()
  void sendMessage()
}

async function launchCall(mode, call) {
  if (!thread.value || callBusy(call)) return
  launchingCall.value = true
  try {
    if (call) await calls.join(call)
    else await calls.start(thread.value.id, mode)
  } finally {
    launchingCall.value = false
  }
}

watch(threads, (next, previous) => {
  const members = new Map(next.map((item) => [item.id, item.membership_id]))
  for (const { id, membership_id: membershipID } of previous) {
    if (members.has(id) && members.get(id) === membershipID) continue
    delete drafts[id]
    delete sendErrors[id]
    retries.delete(id)
  }
  window.dispatchEvent(new CustomEvent('ld:unread', { detail: unread.value }))
})

watch([threadID, membershipKey], () => {
  atEnd.value = true
  newEntries.value = false
  managing.value = false
  void goToEnd()
  void nextTick(() => threadTitle.value?.focus({ preventScroll: true }))
})

watch(
  [
    () => timeline.value.at(-1)?.key,
    () => messages.value.at(-1)?.seq,
    () => detail.value?.loading
  ],
  ([last, latestMessage], [previous, previousMessage]) => {
    if (detail.value?.loadingOlder) return
    if (atEnd.value) void goToEnd()
    else if ((last && last !== previous) || latestMessage > previousMessage)
      newEntries.value = true
  }
)

watch(
  [() => features.calls, membershipKey],
  ([enabled, membership]) => {
    if (enabled && membership) void calls.refresh()
  },
  { immediate: true }
)
</script>

<template>
  <div
    data-testid="chats-view"
    class="flex h-full min-h-0 overflow-hidden bg-background"
  >
    <aside
      class="w-full shrink-0 flex-col border-border bg-background md:w-72 md:border-r lg:w-80"
      :class="threadID ? 'hidden md:flex' : 'flex'"
      aria-label="Chats"
    >
      <div class="shrink-0 space-y-3 border-b border-border p-3 sm:p-4">
        <h1 class="ui-heading">Chats</h1>
        <div class="flex gap-2">
          <Button
            type="button"
            class="flex-1"
            size="sm"
            data-testid="new-chat"
            @click="newKind = 'direct'"
          >
            <MessageSquarePlus class="size-4" aria-hidden="true" />
            New chat
          </Button>
          <Button
            type="button"
            class="flex-1"
            variant="outline"
            size="sm"
            data-testid="new-group"
            @click="newKind = 'group'"
          >
            <UsersRound class="size-4" aria-hidden="true" />
            New group
          </Button>
        </div>
        <div class="relative">
          <Search
            class="pointer-events-none absolute left-2.5 top-2.5 size-4 text-muted-foreground"
            aria-hidden="true"
          />
          <Input
            v-model="search"
            type="search"
            class="pl-9"
            placeholder="Search chats"
            aria-label="Search chats"
          />
        </div>
      </div>
      <div class="min-h-0 flex-1 overflow-y-auto p-2">
        <div v-if="listError" class="p-3 text-sm" role="alert">
          {{ listError }}
          <Button
            type="button"
            variant="link"
            size="sm"
            @click="chat.refreshThreads"
            >Retry</Button
          >
        </div>
        <p
          v-else-if="listLoading"
          class="p-3 text-sm text-muted-foreground"
          role="status"
        >
          Loading chats…
        </p>
        <p
          v-else-if="!visibleThreads.length"
          class="p-3 text-sm text-muted-foreground"
        >
          {{
            search.trim()
              ? 'No matching chats.'
              : 'Your private chats and groups will appear here.'
          }}
        </p>
        <ul v-if="visibleThreads.length" class="space-y-0.5">
          <li v-for="item in visibleThreads" :key="item.id">
            <RouterLink
              :to="{ name: 'chats', params: { thread: item.id } }"
              :data-testid="`chat-thread-${item.id}`"
              :aria-current="item.id === threadID ? 'page' : undefined"
              class="flex items-center gap-2.5 rounded-lg px-2.5 py-2.5 outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
              :class="
                item.id === threadID ? 'bg-accent text-accent-foreground' : ''
              "
            >
              <span
                class="grid size-9 shrink-0 place-items-center rounded-lg bg-muted text-xs font-semibold"
                aria-hidden="true"
              >
                <UsersRound v-if="item.kind === 'group'" class="size-4" />
                <template v-else>{{ initials(item.title) }}</template>
              </span>
              <span class="min-w-0 flex-1">
                <span class="flex min-w-0 items-center justify-between gap-2">
                  <span class="truncate text-sm font-semibold">{{
                    item.title
                  }}</span>
                  <time
                    v-if="item.last_message"
                    :datetime="item.updated_at"
                    :title="formatTimestamp(item.updated_at, fullFormat)"
                    class="shrink-0 text-[11px] text-muted-foreground"
                    >{{ threadTimestamp(item.updated_at) }}</time
                  >
                </span>
                <span class="flex min-w-0 items-center gap-2">
                  <span
                    class="min-w-0 flex-1 truncate text-xs text-muted-foreground"
                    >{{
                      item.last_message ||
                      (item.kind === 'group' ? 'Group chat' : 'Private chat')
                    }}</span
                  >
                  <span
                    v-if="item.unread"
                    class="min-w-5 shrink-0 rounded-full bg-primary px-1 text-center text-xs font-semibold text-primary-foreground"
                    :data-testid="`chat-unread-${item.id}`"
                    :aria-label="`${item.unread} unread`"
                    >{{ item.unread > 99 ? '99+' : item.unread }}</span
                  >
                </span>
              </span>
            </RouterLink>
          </li>
        </ul>
      </div>
    </aside>

    <section
      v-if="thread"
      :key="membershipKey"
      class="flex min-w-0 flex-1 flex-col"
      :aria-label="thread.title"
    >
      <header
        class="flex shrink-0 items-center gap-2 border-b border-border px-2 py-2 sm:px-4"
      >
        <Button as-child variant="ghost" size="icon" class="shrink-0 md:hidden">
          <RouterLink
            :to="{ name: 'chats', params: { thread: '' } }"
            aria-label="Back to chats"
            data-testid="chat-back"
          >
            <ChevronLeft class="size-4" aria-hidden="true" />
          </RouterLink>
        </Button>
        <span
          class="hidden size-9 shrink-0 place-items-center rounded-lg bg-muted text-xs font-semibold sm:grid"
          aria-hidden="true"
        >
          <UsersRound v-if="thread.kind === 'group'" class="size-4" />
          <template v-else>{{ initials(thread.title) }}</template>
        </span>
        <div class="min-w-0 flex-1">
          <h2
            ref="threadTitle"
            tabindex="-1"
            class="ui-heading truncate outline-none"
            :title="thread.title"
          >
            {{ thread.title }}
          </h2>
          <p
            v-if="thread.kind === 'group'"
            class="truncate text-xs text-muted-foreground"
          >
            {{ thread.members?.length ?? 0 }} members
          </p>
          <p
            v-else
            class="flex items-center gap-1.5 truncate text-xs text-muted-foreground"
          >
            <template v-if="peerAvailability">
              <span
                aria-hidden="true"
                class="size-1.5 shrink-0 rounded-full"
                :class="
                  peerAvailability === 'online'
                    ? 'bg-success'
                    : 'bg-muted-foreground'
                "
              ></span>
              <span class="capitalize">{{ peerAvailability }}</span>
            </template>
            <template v-else>Private chat</template>
          </p>
        </div>
        <div class="flex shrink-0 items-center gap-1">
          <template v-if="features.calls && !activeCall">
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="chat-call-audio"
              aria-label="Start audio call"
              title="Start audio call"
              :disabled="callBusy()"
              @click="launchCall('audio')"
              ><Phone class="size-4" aria-hidden="true"
            /></Button>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              data-testid="chat-call-video"
              aria-label="Start video call"
              title="Start video call"
              :disabled="callBusy()"
              @click="launchCall('video')"
              ><Video class="size-4" aria-hidden="true"
            /></Button>
          </template>
          <Button
            v-if="thread.kind === 'group'"
            type="button"
            variant="ghost"
            size="icon"
            data-testid="chat-manage"
            aria-label="Group members and settings"
            title="Group members and settings"
            @click="managing = true"
            ><UsersRound class="size-4" aria-hidden="true"
          /></Button>
        </div>
      </header>

      <div
        v-if="activeCall"
        data-testid="chat-active-call"
        class="flex shrink-0 items-center gap-2 border-b border-border bg-muted/50 px-3 py-2 sm:gap-3 sm:px-4"
      >
        <span
          class="grid size-8 shrink-0 place-items-center rounded-lg bg-background"
          aria-hidden="true"
        >
          <Video v-if="activeCall.mode === 'video'" class="size-4" />
          <Phone v-else class="size-4" />
        </span>
        <div class="min-w-0 flex-1">
          <p class="ui-subheading">
            {{ activeCall.mode === 'video' ? 'Video call' : 'Audio call' }}
            {{ activeCall.state === 'ringing' ? 'ringing' : 'in progress' }}
          </p>
          <p class="text-xs text-muted-foreground">
            {{ activeCall.count ?? 0 }}/{{ activeCall.capacity || 20 }}
            participants
            <template
              v-if="
                activeCall.count >= (activeCall.capacity || 20) &&
                !inCall(activeCall)
              "
            >
              · Call is full</template
            >
          </p>
        </div>
        <Button
          type="button"
          size="sm"
          data-testid="chat-active-call-join"
          :disabled="
            callBusy(activeCall) ||
            (activeCall.count >= (activeCall.capacity || 20) &&
              !inCall(activeCall))
          "
          @click="launchCall(activeCall.mode, activeCall)"
          >{{ inCall(activeCall) ? 'Open call' : 'Join call' }}</Button
        >
      </div>

      <div class="relative min-h-0 flex-1">
        <div
          ref="timelineElement"
          tabindex="0"
          aria-label="Chat history"
          class="h-full overflow-y-auto overscroll-contain [overflow-anchor:none] focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring"
          @scroll.passive="syncAtEnd"
        >
          <div
            class="mx-auto flex min-h-full w-full max-w-3xl flex-col px-3 py-4 sm:px-6"
          >
            <div
              v-if="detail?.error"
              class="mb-3 rounded-md border border-destructive/40 p-3 text-sm"
              role="alert"
            >
              {{ detail.error }}
              <Button
                type="button"
                variant="link"
                size="sm"
                @click="chat.refreshMessages"
                >Retry</Button
              >
            </div>
            <div v-if="detail?.hasOlder" class="mb-4 text-center">
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="chat-load-older"
                :disabled="detail.loadingOlder"
                @click="loadOlder"
                >{{
                  detail.loadingOlder ? 'Loading…' : 'Load older messages'
                }}</Button
              >
              <p
                v-if="detail.olderError"
                class="mt-1 text-sm text-destructive"
                role="alert"
              >
                {{ detail.olderError }}
              </p>
            </div>
            <div
              v-if="detail?.loading"
              class="m-auto text-sm text-muted-foreground"
              role="status"
            >
              Loading messages…
            </div>
            <div
              v-else-if="!timeline.length && !detail?.error"
              class="m-auto flex flex-col items-center gap-2 p-4 text-center"
            >
              <div
                class="grid size-11 place-items-center rounded-xl bg-muted"
                aria-hidden="true"
              >
                <MessageCircle class="size-5 text-muted-foreground" />
              </div>
              <h3 class="ui-subheading">No messages yet</h3>
            </div>
            <ol v-else class="mt-auto space-y-3">
              <li v-for="entry in timeline" :key="entry.key" data-entry>
                <div
                  v-if="entry.day"
                  class="my-4 flex items-center gap-3 text-xs text-muted-foreground"
                >
                  <span class="h-px flex-1 bg-border" aria-hidden="true"></span>
                  {{ entry.day }}
                  <span class="h-px flex-1 bg-border" aria-hidden="true"></span>
                </div>
                <ChatCallCard
                  v-if="entry.call"
                  :call="entry.call"
                  :busy="callBusy(entry.call)"
                  :in-call="inCall(entry.call)"
                  @join="launchCall($event.mode, $event)"
                />
                <article
                  v-else
                  :data-testid="`chat-message-${entry.message.seq}`"
                  class="flex items-start gap-2"
                  :class="
                    String(entry.message.author_id) === String(user.userID)
                      ? 'flex-row-reverse'
                      : ''
                  "
                >
                  <span
                    class="mt-0.5 grid size-8 shrink-0 place-items-center rounded-full bg-muted text-xs font-semibold"
                    aria-hidden="true"
                  >
                    {{ initials(entry.message.author_name) }}
                  </span>
                  <div class="min-w-0 max-w-[85%] space-y-1">
                    <div
                      class="flex flex-wrap items-baseline gap-x-2 text-xs"
                      :class="
                        String(entry.message.author_id) === String(user.userID)
                          ? 'justify-end'
                          : ''
                      "
                    >
                      <span class="break-words font-semibold">{{
                        entry.message.author_name
                      }}</span>
                      <time
                        :datetime="entry.time"
                        :title="formatTimestamp(entry.time, fullFormat)"
                        class="shrink-0 text-muted-foreground"
                        >{{ formatTimestamp(entry.time, timeFormat) }}</time
                      >
                    </div>
                    <p
                      class="w-fit whitespace-pre-wrap rounded-lg px-3 py-2 text-sm [overflow-wrap:anywhere]"
                      :class="
                        String(entry.message.author_id) === String(user.userID)
                          ? 'ml-auto bg-primary/10'
                          : 'bg-muted'
                      "
                    >
                      {{ entry.message.text }}
                    </p>
                  </div>
                </article>
              </li>
            </ol>
          </div>
        </div>
        <Button
          v-if="newEntries"
          type="button"
          variant="outline"
          size="sm"
          class="absolute bottom-3 left-1/2 -translate-x-1/2 shadow-sm"
          data-testid="chat-new-messages"
          @click="goToEnd"
          ><ArrowDown class="size-4" aria-hidden="true" /> New activity</Button
        >
      </div>

      <form
        class="shrink-0 border-t border-border bg-card px-3 py-2.5 sm:px-4"
        @submit.prevent="sendMessage"
      >
        <div class="mx-auto max-w-3xl space-y-1.5">
          <p
            v-if="sendErrors[thread.id]"
            class="text-sm text-destructive"
            role="alert"
          >
            {{ sendErrors[thread.id] }}
          </p>
          <div class="flex items-end gap-2">
            <label for="chat-message-input" class="sr-only">Message</label>
            <textarea
              id="chat-message-input"
              v-model="draft"
              rows="2"
              :maxlength="MESSAGE_LIMIT * 2"
              :aria-invalid="messageTooLong || undefined"
              :aria-describedby="
                messageTooLong ? 'chat-message-limit' : undefined
              "
              data-testid="chat-message-input"
              placeholder="Write a message…"
              class="min-h-10 min-w-0 flex-1 resize-none rounded-md border border-input bg-background px-3 py-2 text-base outline-none placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring sm:text-sm"
              @keydown="onComposerKeydown"
            ></textarea>
            <Button
              type="submit"
              :disabled="
                !draft.trim() || messageTooLong || sending.has(thread.id)
              "
              data-testid="chat-send"
              class="shrink-0"
              aria-label="Send message"
            >
              <Send class="size-4" aria-hidden="true" />
              <span class="hidden sm:inline">{{
                sending.has(thread.id) ? 'Sending…' : 'Send'
              }}</span>
            </Button>
          </div>
          <p
            v-if="messageTooLong"
            id="chat-message-limit"
            class="text-xs text-destructive"
          >
            Use {{ MESSAGE_LIMIT }} characters or fewer.
          </p>
          <p v-else class="hidden text-xs text-muted-foreground sm:block">
            Enter to send · Shift + Enter for a new line
          </p>
        </div>
      </form>
    </section>

    <section
      v-else
      class="min-w-0 flex-1 items-center justify-center p-4 text-center"
      :class="threadID ? 'flex' : 'hidden md:flex'"
    >
      <div class="space-y-3">
        <div
          class="mx-auto grid size-12 place-items-center rounded-xl bg-muted"
          aria-hidden="true"
        >
          <MessageCircle class="size-5 text-muted-foreground" />
        </div>
        <h2 class="ui-heading">
          {{
            threadID
              ? listLoading
                ? 'Loading chat…'
                : listError
                  ? 'Could not open chat'
                  : 'Chat unavailable'
              : 'Select a chat'
          }}
        </h2>
        <Button
          v-if="threadID"
          as-child
          type="button"
          variant="outline"
          size="sm"
        >
          <RouterLink
            :to="{ name: 'chats', params: { thread: '' } }"
            data-testid="chat-back"
            >Back to chats</RouterLink
          >
        </Button>
      </div>
    </section>

    <NewChatDialog
      v-if="newKind"
      :kind="newKind"
      :user-id="user.userID"
      :load-agents="chat.getAgents"
      :create="chat.create"
      @close="newKind = ''"
      @created="openThread"
    />
    <ManageGroupDialog
      v-if="managing && thread?.kind === 'group'"
      :thread="thread"
      :user-id="user.userID"
      :load-agents="chat.getAgents"
      :manage="chat.manage"
      @close="managing = false"
      @left="openThread('')"
    />
  </div>
</template>
