<script setup lang="ts">
defineProps<{ title: string }>()
</script>

<template>
  <div class="mx-auto max-w-5xl px-5 py-10 @2xl:px-10">
    <h1 class="type-title">{{ title }}</h1>
    <p class="type-secondary mt-1">This page isn't built yet.</p>
  </div>
</template>
