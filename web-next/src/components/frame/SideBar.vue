<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useNavigation } from '@/composables/useNavigation'
import { DOWNLOADS, HOME, LIBRARY, MATCHING, REQUESTS, SEARCH, SETTINGS } from '@/lib/navigation'
import { useAppStore } from '@/stores/app'
import AccountMenu from './AccountMenu.vue'
import NavList from './NavList.vue'
import NotificationsLink from './NotificationsLink.vue'

const app = useAppStore()
const route = useRoute()
const { section, visibleGroups } = useNavigation()

const groups = computed(
  () =>
    section.value?.groups ??
    visibleGroups([
      { links: [SEARCH, HOME, LIBRARY] },
      { label: 'Activity', links: [REQUESTS, DOWNLOADS, MATCHING] },
      { links: [SETTINGS] },
    ]),
)

// Where the way out of a section leads: the page it was opened from.
const lastPage = ref('/')
watch(
  () => route.fullPath,
  (path) => {
    if (!section.value) lastPage.value = path
  },
  { immediate: true },
)
</script>

<template>
  <div class="w-52 shrink-0 flex-col lg:w-57">
    <div class="flex h-12 items-center justify-between gap-2 pr-1 pl-1">
      <UButton
        v-if="section"
        :to="lastPage"
        color="neutral"
        variant="ghost"
        icon="i-lucide-chevron-left"
        :label="section.label"
        :aria-label="`Leave ${section.label}`"
        class="px-1.5 pointer-coarse:px-1.5"
      />
      <span v-else class="type-section truncate px-2.5">{{ app.config.siteTitle }}</span>
      <NotificationsLink />
    </div>
    <nav
      :aria-label="section?.label ?? 'Main'"
      class="-mx-1 min-h-0 flex-1 overflow-y-auto px-2 py-2"
    >
      <NavList :groups="groups" />
    </nav>
    <AccountMenu named class="m-1" />
  </div>
</template>
