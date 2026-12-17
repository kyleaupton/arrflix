<script setup lang="ts">
import { ref, watch } from 'vue'
import { useMediaQuery } from '@vueuse/core'

defineProps<{ title: string; description?: string }>()
defineSlots<{
  /** The button that opens it. Optional when `open` is bound. */
  trigger?: () => unknown
  default: () => unknown
  footer?: () => unknown
}>()
const open = defineModel<boolean>('open', { default: false })

// Held while open: swapping on rotation would remount the content and lose
// whatever was typed in it.
const narrow = useMediaQuery('(max-width: 639px)')
const asSheet = ref(narrow.value)
watch([narrow, open], () => {
  if (!open.value) asSheet.value = narrow.value
})
</script>

<template>
  <UDrawer v-if="asSheet" v-model:open="open" :title="title" :description="description">
    <slot name="trigger" />
    <template #body><slot /></template>
    <template v-if="$slots.footer" #footer><slot name="footer" /></template>
  </UDrawer>
  <UModal v-else v-model:open="open" :title="title" :description="description">
    <slot name="trigger" />
    <template #body><slot /></template>
    <template v-if="$slots.footer" #footer><slot name="footer" /></template>
  </UModal>
</template>
