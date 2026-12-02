<script setup lang="ts">
import { computed } from 'vue'
import { CircleAlert, CircleCheck, CircleHelp, CircleX, LoaderCircle } from 'lucide-vue-next'
import type { PathCheck } from '@/client/types.gen'
import { libraryVerdictText, pathCheckSummary } from './pathCheckText'

const props = defineProps<{
  check: PathCheck | null
  checking: boolean
  downloaderName: string
}>()

const summary = computed(() =>
  props.check ? pathCheckSummary(props.check, props.downloaderName) : null,
)

const toneClass = {
  ok: 'text-green-600 dark:text-green-500',
  maybe: 'text-amber-600 dark:text-amber-500',
  problem: 'text-destructive',
  muted: 'text-muted-foreground',
} as const
</script>

<template>
  <div class="rounded-md border p-3 text-sm" data-testid="path-check-result" aria-live="polite">
    <p v-if="!summary" class="flex items-center gap-2 text-muted-foreground">
      <LoaderCircle v-if="checking" class="size-4 shrink-0 animate-spin" />
      {{
        checking
          ? `Checking whether Arrflix can see ${downloaderName}'s downloads…`
          : `Test the connection to check whether Arrflix can see ${downloaderName}'s downloads.`
      }}
    </p>
    <template v-else>
      <p class="flex items-center gap-2 font-medium" :class="toneClass[summary.tone]">
        <CircleCheck v-if="summary.tone === 'ok'" class="size-4 shrink-0" />
        <CircleAlert v-else-if="summary.tone === 'maybe'" class="size-4 shrink-0" />
        <CircleX v-else-if="summary.tone === 'problem'" class="size-4 shrink-0" />
        <CircleHelp v-else class="size-4 shrink-0" />
        <span>{{ summary.headline }}</span>
        <LoaderCircle
          v-if="checking"
          class="ml-auto size-4 shrink-0 animate-spin text-muted-foreground"
        />
      </p>
      <p
        v-for="(line, i) in summary.details"
        :key="i"
        class="mt-1 pl-6 break-words text-muted-foreground"
      >
        {{ line }}
      </p>
      <ul v-if="check?.libraries?.length" class="mt-2 flex flex-col gap-0.5 pl-6">
        <li v-for="lib in check.libraries" :key="lib.libraryId" class="break-words">
          <span class="font-medium">{{ lib.libraryName }}:</span>{{ ' '
          }}<span
            :class="
              lib.verdict === 'hardlink'
                ? 'text-green-600 dark:text-green-500'
                : 'text-amber-600 dark:text-amber-500'
            "
          >
            {{ libraryVerdictText(lib) }}
          </span>
        </li>
      </ul>
    </template>
  </div>
</template>
