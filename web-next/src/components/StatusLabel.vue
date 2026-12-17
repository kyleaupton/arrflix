<script setup lang="ts">
import { computed } from 'vue'
import { titleStatus, type StatusTone } from '@/lib/titleStatus'

const props = defineProps<{
  state: string
  /** Replaces the state's own label when there is something more exact to say. */
  label?: string
  /** For what the state alone can't tell, such as a search that has taken too long. */
  tone?: StatusTone
}>()

const COLOR: Record<StatusTone, string> = {
  ready: 'text-success',
  working: 'text-info',
  stuck: 'text-warning',
  waiting: 'text-muted',
  failed: 'text-error',
}

const look = computed(() => titleStatus(props.state))
const tone = computed(() => props.tone ?? look.value.tone)
// Ready is the normal case in a library, so only its icon is coloured: a list
// that is mostly fine stays quiet, and what isn't stands out.
const textColor = computed(() => COLOR[tone.value === 'ready' ? 'waiting' : tone.value])
</script>

<template>
  <span class="type-secondary inline-flex min-w-0 items-start gap-1.5" :class="textColor">
    <UIcon :name="look.icon" class="mt-[0.15em] size-4 shrink-0" :class="COLOR[tone]" />
    <span class="min-w-0">{{ label ?? look.label }}</span>
  </span>
</template>
