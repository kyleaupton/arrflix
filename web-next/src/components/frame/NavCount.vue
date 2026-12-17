<script setup lang="ts">
defineProps<{ count: number; meaning: string }>()
</script>

<template>
  <span v-if="count > 0" class="text-xs font-medium tabular-nums">
    <span aria-hidden="true">{{ count > 99 ? '99+' : count }}</span>
    <span class="sr-only">{{ `, ${count} ${meaning}` }}</span>
  </span>
</template>
