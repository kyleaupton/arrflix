<script setup lang="ts">
import { useNavigation } from '@/composables/useNavigation'
import { NOTIFICATIONS } from '@/lib/navigation'
import NavCount from './NavCount.vue'

const { counts, isCurrent, visible } = useNavigation()
</script>

<template>
  <UButton
    v-for="link in visible([NOTIFICATIONS])"
    :key="link.to"
    :to="link.to"
    color="neutral"
    variant="ghost"
    square
    :aria-current="isCurrent(link.to) ? 'page' : undefined"
    class="relative aria-[current]:bg-white/8"
  >
    <UIcon :name="link.icon" class="size-4.5" />
    <span class="sr-only">{{ link.label }}</span>
    <NavCount
      v-bind="counts[link.to]"
      class="absolute -top-0.5 -right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-inverted px-1 text-[0.625rem]! text-inverted"
    />
  </UButton>
</template>
