<script setup lang="ts">
import { computed } from 'vue'
import { Bell, Bug, KeyRound, MonitorSmartphone } from 'lucide-vue-next'
import SidebarLayout, { type NavGroup, type NavItem } from '@/layouts/SidebarLayout.vue'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()

// Per-user preferences — available to every authenticated role. One unlabeled
// group renders as a flat section list. Access tokens needs
// api_tokens.manage.own, so it is hidden from anyone without it.
const groups = computed<NavGroup[]>(() => [
  {
    items: [
      { label: 'Notifications', to: '/preferences/notifications', icon: Bell },
      { label: 'Devices', to: '/preferences/devices', icon: MonitorSmartphone },
      ...(auth.can('api_tokens.manage.own')
        ? [{ label: 'Access tokens', to: '/preferences/access-tokens', icon: KeyRound } as NavItem]
        : []),
      { label: 'Developer', to: '/preferences/developer', icon: Bug },
    ],
  },
])
</script>

<template>
  <SidebarLayout title="Preferences" base-path="/preferences" :groups="groups" />
</template>
