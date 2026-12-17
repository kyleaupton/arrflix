<script setup lang="ts">
import { useNavigation } from '@/composables/useNavigation'
import type { NavGroup } from '@/lib/navigation'
import NavCount from './NavCount.vue'

// Links are a plain list, so each group's name labels its own.
defineProps<{ groups: NavGroup[]; large?: boolean }>()
const { counts, isCurrent } = useNavigation()
</script>

<template>
  <div class="flex flex-col gap-5">
    <div v-for="(group, i) in groups" :key="group.label ?? i" class="flex flex-col gap-1">
      <span v-if="group.label" class="px-2.5 text-xs font-medium text-dimmed" aria-hidden="true">{{
        group.label
      }}</span>
      <ul class="flex flex-col gap-0.5" :aria-label="group.label">
        <li v-for="link in group.links" :key="link.to">
          <RouterLink
            :to="link.to"
            :aria-current="isCurrent(link.to) ? 'page' : undefined"
            class="flex items-center gap-2.5 rounded-md px-2.5 font-medium text-toned hover:bg-white/5 aria-[current]:bg-white/8 aria-[current]:text-highlighted"
            :class="large ? 'h-12 text-base' : 'h-8.5 text-sm pointer-coarse:h-11'"
          >
            <UIcon :name="link.icon" class="shrink-0" :class="large ? 'size-5' : 'size-4'" />
            <span class="min-w-0 flex-1 truncate">{{ link.label }}</span>
            <NavCount v-if="counts[link.to]" v-bind="counts[link.to]" class="text-muted" />
          </RouterLink>
        </li>
      </ul>
    </div>
  </div>
</template>
