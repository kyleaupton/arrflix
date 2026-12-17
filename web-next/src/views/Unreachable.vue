<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useEventListener } from '@vueuse/core'
import { startSession } from '@/lib/startSession'

const trying = ref(false)

async function retry() {
  if (trying.value) return
  trying.value = true
  await startSession()
  trying.value = false
}

let timer: ReturnType<typeof setInterval>
onMounted(() => (timer = setInterval(retry, 5000)))
onUnmounted(() => clearInterval(timer))
useEventListener(window, 'online', retry)
</script>

<template>
  <main class="flex min-h-(--screen) flex-col items-center justify-center gap-4 p-6 text-center">
    <h1 class="text-xl font-semibold">Can't reach the server</h1>
    <p class="text-muted">Arrflix keeps trying, and opens as soon as it answers.</p>
    <UButton label="Try now" color="neutral" :loading="trying" @click="retry" />
  </main>
</template>
