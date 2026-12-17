<script setup lang="ts">
import { HOME } from '@/lib/navigation'
</script>

<!-- An installed app has no address bar, so this has to offer a way out. -->
<template>
  <UEmpty
    class="py-20"
    icon="i-lucide-map-pin-off"
    title="There's no page here"
    description="It may have moved, or it isn't in this version of the app."
    :actions="[{ label: 'Go to Home', to: HOME.to, color: 'neutral', variant: 'soft' }]"
  />
</template>
