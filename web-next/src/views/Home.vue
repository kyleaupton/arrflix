<script setup lang="ts">
import { ref } from 'vue'
import type { EventsStreamResponse } from '@/client/types.gen'
import { useRealtimeListener } from '@/realtime/useRealtimeListener'
import { useRealtimeStatus } from '@/realtime/useRealtimeStatus'
import { useAuthStore } from '@/stores/auth'

type EventName = EventsStreamResponse[number]['event']

// A record rather than a list, so an event added to the API fails type-check
// until it is named here.
const EVENTS: Record<EventName, true> = {
  download_job_updated: true,
  import_task_updated: true,
  ping: true,
  proposal_updated: true,
  ready: true,
  request_queue_updated: true,
  resume_gap: true,
  scan_completed: true,
  scan_failed: true,
  scan_progress: true,
  scan_started: true,
  title_progress: true,
  title_status: true,
  unmatched_files_updated: true,
  want_updated: true,
}

const auth = useAuthStore()
const devPages = import.meta.env.DEV || import.meta.env.MODE === 'phone'
const { status } = useRealtimeStatus()

const latest = ref<{ name: string; at: string } | null>(null)
for (const name of Object.keys(EVENTS)) {
  useRealtimeListener(name, () => {
    latest.value = { name, at: new Date().toLocaleTimeString() }
  })
}
</script>

<template>
  <div class="mx-auto max-w-5xl px-5 py-10 @2xl:px-10">
    <h1 class="type-title mb-4">Home</h1>
    <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
      <dt class="text-muted">Signed in as</dt>
      <dd>{{ auth.user?.name ?? auth.user?.email }}</dd>
      <dt class="text-muted">Connection</dt>
      <dd>{{ status }}</dd>
      <dt class="text-muted">Latest event</dt>
      <dd>{{ latest ? `${latest.name} at ${latest.at}` : 'None yet' }}</dd>
    </dl>
    <RouterLink v-if="devPages" to="/dev/phone" class="mt-6 inline-block underline"
      >Phone checks</RouterLink
    >
  </div>
</template>
