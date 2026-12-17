<script setup lang="ts">
defineProps<{
  label: string
  description?: string
  error?: string
  /** Keeps a small control, such as a switch, beside its label on a phone. */
  inline?: boolean
}>()
</script>

<template>
  <UFormField
    :label="label"
    :description="description"
    :error="error"
    orientation="horizontal"
    class="gap-x-8 gap-y-2.5 py-4 sm:flex-row sm:items-center"
    :class="inline ? 'items-center' : 'flex-col items-stretch'"
    :ui="{
      wrapper: 'min-w-0 sm:max-w-md',
      label: 'type-body',
      description: 'type-secondary text-pretty',
      container: inline ? 'shrink-0' : 'shrink-0 sm:flex sm:w-64 sm:flex-col sm:items-end',
    }"
  >
    <slot />
  </UFormField>
</template>
