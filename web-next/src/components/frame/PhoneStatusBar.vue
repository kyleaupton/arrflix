<script setup lang="ts">
import { computed } from 'vue'
import { useWindowScroll } from '@vueuse/core'

const props = defineProps<{
  /** The page's artwork runs behind the status bar. */
  overArtwork?: boolean
}>()

const { y } = useWindowScroll()
const clear = computed(() => props.overArtwork && y.value < 24)
</script>

<!-- An installed app's page runs behind the phone's clock and battery. This keeps
     them readable while the page scrolls past. No height anywhere else. -->
<template>
  <div
    class="pointer-events-none fixed inset-x-0 top-0 z-30 h-[env(safe-area-inset-top)]"
    :class="
      clear ? 'bg-linear-to-b from-black/60 to-transparent' : 'bg-default/90 backdrop-blur-xl'
    "
  />
</template>
