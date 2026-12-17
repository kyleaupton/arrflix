<script setup lang="ts">
import { computed, ref } from 'vue'
import type { DropdownMenuItem } from '@nuxt/ui'
import { useNavigation } from '@/composables/useNavigation'
import { PREFERENCES, type NavLink } from '@/lib/navigation'
import { useAuthStore } from '@/stores/auth'

const props = defineProps<{
  /** Links this user can open that the frame has no other place for. */
  links?: NavLink[]
  /** Shows the user's name beside the avatar. */
  named?: boolean
}>()

const auth = useAuthStore()
const { visible } = useNavigation()
const name = computed(() => auth.user?.name ?? auth.user?.email ?? 'Account')

const items = computed<DropdownMenuItem[][]>(() => [
  props.named ? [] : [{ type: 'label', label: name.value }],
  visible([PREFERENCES, ...(props.links ?? [])]).map(({ to, label, icon }) => ({
    to,
    label,
    icon,
    onSelect: () => (followed.value = true),
  })),
  [{ label: 'Sign out', icon: 'i-lucide-log-out', onSelect: () => void auth.logout() }],
])

// A closing menu hands focus back to its button, which is wrong once one of its
// links was followed.
const followed = ref(false)
function onCloseAutoFocus(event: Event) {
  if (!followed.value) return
  followed.value = false
  event.preventDefault()
  document.getElementById('page')?.focus({ preventScroll: true })
}
</script>

<template>
  <UDropdownMenu :items="items" :content="{ align: named ? 'start' : 'end', onCloseAutoFocus }">
    <UButton
      color="neutral"
      variant="ghost"
      :square="!named"
      :aria-label="named ? undefined : 'Account'"
      :class="named ? 'justify-start gap-2.5 px-2' : 'rounded-full p-1'"
    >
      <UAvatar :text="name[0]?.toUpperCase()" size="sm" aria-hidden="true" />
      <span v-if="named" class="min-w-0 truncate">{{ name }}</span>
    </UButton>
  </UDropdownMenu>
</template>
