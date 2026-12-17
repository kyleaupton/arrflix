<script setup lang="ts">
import { watch } from 'vue'
import { useRouter } from 'vue-router'
import { useMediaQuery } from '@vueuse/core'
import NavList from '@/components/frame/NavList.vue'
import { useNavigation } from '@/composables/useNavigation'

// The list of a section's pages. Wider screens keep that list beside the page,
// so there the first page opens instead.
const router = useRouter()
const { section } = useNavigation()
const wide = useMediaQuery('(min-width: 48rem)')

watch(
  wide,
  () => {
    const first = section.value?.groups[0]?.links[0]
    if (wide.value && first) void router.replace(first.to)
  },
  { immediate: true },
)
</script>

<template>
  <div v-if="section && !wide" class="px-5 py-6">
    <h1 class="type-title mb-5">{{ section.label }}</h1>
    <nav :aria-label="section.label" class="-mx-2.5">
      <NavList :groups="section.groups" large />
    </nav>
  </div>
</template>
