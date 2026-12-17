<script setup lang="ts">
import { computed } from 'vue'
import { useWindowScroll } from '@vueuse/core'
import { useNavigation } from '@/composables/useNavigation'
import { DOWNLOADS, HOME, LIBRARY, MATCHING, REQUESTS, SEARCH, SETTINGS } from '@/lib/navigation'
import { useAppStore } from '@/stores/app'
import AccountMenu from './AccountMenu.vue'
import NotificationsLink from './NotificationsLink.vue'

const props = defineProps<{
  /** The page's artwork runs behind the bar. */
  overArtwork?: boolean
}>()

const app = useAppStore()
const { isCurrent, visible } = useNavigation()
const { y } = useWindowScroll()
const clear = computed(() => props.overArtwork && y.value < 24)
</script>

<template>
  <header
    id="top-bar"
    class="fixed inset-x-0 top-0 z-30 pt-[env(safe-area-inset-top)] transition-colors motion-reduce:transition-none"
    :class="
      clear
        ? ''
        : ['bg-default/90 backdrop-blur-xl', y > 0 ? 'shadow-[0_1px_0_var(--ui-border)]' : '']
    "
  >
    <!-- Dark enough behind the links that white text passes contrast on a white image. -->
    <div
      class="pointer-events-none absolute inset-x-0 top-0 h-28 bg-linear-to-b from-black/80 via-black/65 via-60% to-transparent transition-opacity motion-reduce:transition-none"
      :class="clear ? 'opacity-100' : 'opacity-0'"
    />
    <div
      class="relative mx-auto flex h-16 max-w-7xl items-center gap-1 pr-[max(1.5rem,env(safe-area-inset-right))] pl-[max(1.5rem,env(safe-area-inset-left))] lg:px-8"
    >
      <span class="type-section mr-4 truncate lg:mr-6">{{ app.config.siteTitle }}</span>
      <nav aria-label="Main" class="flex gap-1">
        <RouterLink
          v-for="link in visible([HOME, LIBRARY, REQUESTS])"
          :key="link.to"
          :to="link.to"
          :aria-current="isCurrent(link.to) ? 'page' : undefined"
          class="flex h-9 items-center rounded-md px-3 text-sm font-medium text-default hover:bg-white/10 aria-[current]:bg-white/12 aria-[current]:text-highlighted pointer-coarse:h-11"
          >{{ link.label }}</RouterLink
        >
      </nav>
      <div class="ml-auto flex items-center gap-1">
        <UButton
          v-for="link in visible([SEARCH])"
          :key="link.to"
          :to="link.to"
          color="neutral"
          variant="ghost"
          square
          :aria-current="isCurrent(link.to) ? 'page' : undefined"
          class="aria-[current]:bg-white/8"
        >
          <UIcon :name="link.icon" class="size-4.5" />
          <span class="sr-only">{{ link.label }}</span>
        </UButton>
        <NotificationsLink />
        <AccountMenu :links="[DOWNLOADS, MATCHING, SETTINGS]" />
      </div>
    </div>
  </header>
</template>
