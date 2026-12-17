<script setup lang="ts">
defineProps<{
  title: string
  description?: string
  retrying?: boolean
}>()
const emit = defineEmits<{ retry: [] }>()
</script>

<template>
  <div role="alert">
    <UEmpty icon="i-lucide-circle-alert" :title="title" :description="description">
      <template #actions>
        <UButton
          label="Try again"
          color="neutral"
          variant="soft"
          :loading="retrying"
          @click="emit('retry')"
        />
      </template>
    </UEmpty>
  </div>
</template>
