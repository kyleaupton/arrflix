<script setup lang="ts">
import { watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useQueryClient } from '@tanstack/vue-query'
import AppFrame from '@/components/frame/AppFrame.vue'
import { useServiceWorker } from '@/composables/useServiceWorker'
import { useSessionKeepalive } from '@/composables/useSessionKeepalive'
import { useVisibleArea } from '@/composables/useVisibleArea'
import { connect, reset } from '@/realtime/connection'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import Starting from '@/views/Starting.vue'
import Unreachable from '@/views/Unreachable.vue'

const app = useAppStore()
const auth = useAuthStore()
const router = useRouter()
const route = useRoute()
const queryClient = useQueryClient()

useSessionKeepalive()
useServiceWorker()
useVisibleArea()

// The session's two edges, whatever caused them. This is the app's only event
// stream: the cache bindings (realtime/bindings.ts) and useRealtimeListener both
// read from it, so nothing else opens one.
watch(
  () => app.isReady && auth.isAuthenticated,
  async (signedIn, wasSignedIn) => {
    if (signedIn) return connect()
    reset()
    if (!wasSignedIn) return
    const { meta, fullPath } = router.currentRoute.value
    if (!meta.public) {
      await router.replace({ path: '/login', query: auth.expired ? { redirect: fullPath } : {} })
    }
    // Cached answers belong to whoever was signed in. Cleared once their page is
    // gone, so it doesn't refetch on the way out.
    queryClient.clear()
  },
  { immediate: true },
)
</script>

<template>
  <UApp :toaster="{ progress: false }">
    <Unreachable v-if="app.unreachable" />
    <Starting v-else-if="!app.isReady" />
    <!-- Nothing matches until the first navigation settles, which is also when it
         is known whether the page needs a frame. -->
    <AppFrame v-else-if="route.matched.length && !route.meta.public">
      <RouterView />
    </AppFrame>
    <RouterView v-else />
  </UApp>
</template>
