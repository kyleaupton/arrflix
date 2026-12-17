<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import ResponsiveDialog from '@/components/ResponsiveDialog.vue'
import { useNavigation } from '@/composables/useNavigation'
import {
  DOWNLOADS,
  HOME,
  LIBRARY,
  MATCHING,
  NOTIFICATIONS,
  PREFERENCES,
  REQUESTS,
  SEARCH,
  SETTINGS,
} from '@/lib/navigation'
import { useAuthStore } from '@/stores/auth'
import NavCount from './NavCount.vue'
import NavList from './NavList.vue'

const auth = useAuthStore()
const route = useRoute()
const { counts, isCurrent, visible, visibleGroups } = useNavigation()

const tabs = computed(() => visible([HOME, SEARCH, REQUESTS]))
const more = computed(() =>
  visibleGroups([
    { links: [LIBRARY, DOWNLOADS, MATCHING, NOTIFICATIONS] },
    { links: [PREFERENCES, SETTINGS] },
  ]),
)
const moreWaiting = computed(() =>
  more.value.some(({ links }) => links.some(({ to }) => (counts.value[to]?.count ?? 0) > 0)),
)
const inMore = computed(() => !tabs.value.some(({ to }) => isCurrent(to)))

const open = ref(false)
watch(
  () => route.fullPath,
  () => (open.value = false),
)

const tab =
  'relative flex min-w-0 flex-1 flex-col items-center justify-center gap-1 text-[0.6875rem] font-medium text-muted aria-[current]:text-highlighted'
</script>

<template>
  <div
    class="fixed inset-x-0 bottom-0 z-30 flex h-(--tab-bar) border-t border-default bg-nav pr-[env(safe-area-inset-right)] pb-[env(safe-area-inset-bottom)] pl-[env(safe-area-inset-left)]"
  >
    <nav aria-label="Tabs" class="flex flex-1">
      <RouterLink
        v-for="link in tabs"
        :key="link.to"
        :to="link.to"
        :class="tab"
        :aria-current="isCurrent(link.to) ? 'page' : undefined"
      >
        <UIcon :name="link.icon" class="size-5.5" />
        {{ link.label }}
        <NavCount
          v-if="counts[link.to]"
          v-bind="counts[link.to]"
          class="absolute top-1 left-1/2 ml-1 flex h-4 min-w-4 items-center justify-center rounded-full bg-inverted px-1 text-[0.625rem]! text-inverted"
        />
      </RouterLink>
      <button
        type="button"
        :class="tab"
        aria-haspopup="dialog"
        :aria-current="inMore ? 'true' : undefined"
        @click="open = true"
      >
        <span class="relative flex">
          <UIcon name="i-lucide-ellipsis" class="size-5.5" />
          <span
            v-if="moreWaiting"
            class="absolute -top-0.5 -right-0.5 size-2 rounded-full bg-inverted"
          />
        </span>
        More
        <span v-if="moreWaiting" class="sr-only">, something is waiting</span>
      </button>
    </nav>

    <ResponsiveDialog
      v-model:open="open"
      :title="auth.user?.name ?? 'More'"
      :description="auth.user?.email ?? undefined"
    >
      <nav aria-label="More" class="-mx-2.5">
        <NavList :groups="more" large />
      </nav>
      <div class="mt-3 border-t border-default pt-3">
        <UButton
          color="neutral"
          variant="ghost"
          icon="i-lucide-log-out"
          label="Sign out"
          block
          class="-mx-2.5 h-12 w-[calc(100%+1.25rem)] justify-start gap-2.5 px-2.5 text-base pointer-coarse:px-2.5"
          :ui="{ leadingIcon: 'size-5' }"
          @click="auth.logout()"
        />
      </div>
    </ResponsiveDialog>
  </div>
</template>
