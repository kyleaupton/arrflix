<script setup lang="ts">
import { onMounted, ref, useTemplateRef } from 'vue'
import { useEventListener } from '@vueuse/core'
import { notificationPreferencesSet } from '@/client/sdk.gen'
import ResponsiveDialog from '@/components/ResponsiveDialog.vue'
import { problemMessage } from '@/lib/api'
import { enablePush } from '@/lib/push'
import { useRealtimeStatus } from '@/realtime/useRealtimeStatus'
import { useAuthStore } from '@/stores/auth'

// What can only be checked on a real phone, in one place.
const { status } = useRealtimeStatus()
const auth = useAuthStore()
const build = import.meta.env.VITE_BUILD ?? 'Development'
const installed = matchMedia('(display-mode: standalone)').matches
const worker = ref(navigator.serviceWorker?.controller ? 'Running' : 'Not running')

const probe = useTemplateRef('probe')
const insets = ref('')
function measure() {
  if (!probe.value) return
  const { paddingTop, paddingRight, paddingBottom, paddingLeft } = getComputedStyle(probe.value)
  insets.value = [paddingTop, paddingRight, paddingBottom, paddingLeft].join(' ')
}
onMounted(measure)
useEventListener(window, 'resize', measure)

const push = ref('')
const asking = ref(false)
async function turnOnPush() {
  asking.value = true
  try {
    const allowed = await enablePush()
    if (allowed && auth.can('requests.view.any')) {
      // A new request is the push with a page of its own to open.
      await notificationPreferencesSet<true>({
        throwOnError: true,
        body: { bundle: 'admin_alerts', target: 'push', enabled: true },
      })
    }
    push.value = allowed ? 'On for this device' : 'Not allowed'
  } catch (err) {
    push.value = problemMessage(err, err instanceof Error ? err.message : 'Failed')
  } finally {
    asking.value = false
  }
}

const rows = Array.from({ length: 40 }, (_, i) => `Row ${i + 1}`)
</script>

<template>
  <div class="mx-auto max-w-5xl space-y-6 px-5 py-10 @2xl:px-10">
    <div
      ref="probe"
      class="invisible absolute pt-[env(safe-area-inset-top)] pr-[env(safe-area-inset-right)] pb-[env(safe-area-inset-bottom)] pl-[env(safe-area-inset-left)]"
    />
    <h1 class="type-title">Phone checks</h1>
    <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
      <dt class="text-muted">Built</dt>
      <dd>{{ build }}</dd>
      <dt class="text-muted">Opened from</dt>
      <dd>{{ installed ? 'Home screen' : 'Browser' }}</dd>
      <dt class="text-muted">Service worker</dt>
      <dd>{{ worker }}</dd>
      <dt class="text-muted">Connection</dt>
      <dd>{{ status }}</dd>
      <dt class="text-muted">Safe areas</dt>
      <dd>{{ insets }}</dd>
      <dt class="text-muted">Push</dt>
      <dd>{{ push || 'Not asked' }}</dd>
    </dl>
    <div class="flex flex-wrap gap-2">
      <UButton
        label="Turn on push"
        color="neutral"
        variant="soft"
        :loading="asking"
        @click="turnOnPush"
      />
      <ResponsiveDialog title="Sheet with fields" description="The last field is the one to watch.">
        <template #trigger>
          <UButton label="Open a sheet" color="neutral" variant="soft" />
        </template>
        <div class="space-y-4">
          <UFormField v-for="n in 5" :key="n" :label="`Field ${n}`">
            <UInput class="w-full" />
          </UFormField>
        </div>
        <template #footer>
          <UButton label="Save" color="neutral" block />
        </template>
      </ResponsiveDialog>
    </div>
    <p class="type-secondary">Scroll down, open a row, then swipe back.</p>
    <ul>
      <li v-for="(row, i) in rows" :key="row" class="border-b border-default">
        <RouterLink :to="i % 2 ? '/dev/artwork' : '/library'" class="block py-4">{{
          row
        }}</RouterLink>
      </li>
    </ul>
  </div>
</template>
