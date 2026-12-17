<script setup lang="ts">
import { computed, nextTick, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useNavigation } from '@/composables/useNavigation'
import { SEARCH } from '@/lib/navigation'
import { useAuthStore } from '@/stores/auth'
import NavList from './NavList.vue'
import PhoneStatusBar from './PhoneStatusBar.vue'
import SideBar from './SideBar.vue'
import TabBar from './TabBar.vue'
import TopBar from './TopBar.vue'

const route = useRoute()
const router = useRouter()
const { section, visible } = useNavigation()

// Read once: signing out clears the user before the page has left the screen,
// and the next sign-in mounts a new frame.
const operator = useAuthStore().isOperatorPerspective

// On a phone a section is a list that opens its pages, so each leads back to it.
const backTo = computed(() =>
  section.value && route.path !== section.value.to ? section.value : undefined,
)

const page = useTemplateRef('page')

// Puts the keyboard in the page it just opened, where it also scrolls the panel.
watch(
  () => route.path,
  async () => {
    await nextTick()
    if (!page.value?.contains(document.activeElement)) page.value?.focus({ preventScroll: true })
  },
)

defineShortcuts({
  meta_k: {
    usingInput: true,
    handler: () => {
      if (visible([SEARCH]).length) void router.push(SEARCH.to)
    },
  },
})
</script>

<!-- The page sits in the same element at every width, so resizing or rotating
     never remounts it. Pages size themselves by that element (@container), not by
     the window, which is how they stay unaware of what surrounds them. -->
<template>
  <div
    class="bg-default"
    :class="
      operator
        ? 'md:flex md:h-(--screen) md:gap-2 md:bg-nav md:pt-[max(0.5rem,env(safe-area-inset-top))] md:pr-[max(0.5rem,env(safe-area-inset-right))] md:pb-[max(0.5rem,env(safe-area-inset-bottom))] md:pl-[max(0.5rem,env(safe-area-inset-left))]'
        : section &&
          'md:mx-auto md:flex md:max-w-7xl md:pr-3.5 md:pl-[max(0.875rem,env(safe-area-inset-left))] lg:px-5.5'
    "
  >
    <!-- Focused rather than followed: a hash would become a history entry. -->
    <button
      type="button"
      class="fixed top-[max(0.5rem,env(safe-area-inset-top))] left-[max(0.5rem,env(safe-area-inset-left))] z-50 -translate-y-40 rounded-md bg-inverted px-4 py-2.5 text-sm font-medium text-inverted focus:translate-y-0"
      @click="page?.focus()"
    >
      Skip to page
    </button>

    <PhoneStatusBar v-if="!backTo" class="md:hidden" :over-artwork="route.meta.artwork" />
    <SideBar v-if="operator" class="hidden md:flex" />
    <TopBar v-else class="hidden md:block" :over-artwork="route.meta.artwork" />
    <nav
      v-if="!operator && section"
      :aria-label="section.label"
      class="sticky top-[calc(4rem+env(safe-area-inset-top))] hidden w-52 shrink-0 self-start pt-10 md:block lg:w-57"
    >
      <NavList :groups="section.groups" />
    </nav>

    <main
      id="page"
      ref="page"
      tabindex="-1"
      class="@container relative min-w-0 flex-1 pr-(--page-right) pb-(--page-bottom) pl-(--page-left) outline-none [--page-bottom:max(var(--tab-bar),env(safe-area-inset-bottom))] [--page-left:env(safe-area-inset-left)] [--page-right:env(safe-area-inset-right)] [--page-top:env(safe-area-inset-top)]"
      :class="[
        operator
          ? 'md:overflow-y-auto md:rounded-xl md:bg-default md:ring md:ring-default md:[--page-bottom:0px] md:[--page-left:0px] md:[--page-right:0px] md:[--page-top:0px]'
          : 'md:[--page-top:calc(4rem+env(safe-area-inset-top))]',
        !operator && section ? 'md:[--page-left:0px]' : '',
        route.meta.artwork ? '' : 'pt-(--page-top)',
      ]"
    >
      <div
        v-if="backTo"
        class="sticky top-0 z-20 -mt-(--page-top) -mr-(--page-right) -ml-(--page-left) border-b border-default bg-default/90 pt-(--page-top) pr-(--page-right) pl-(--page-left) backdrop-blur-xl md:hidden"
      >
        <UButton
          :to="backTo.to"
          color="neutral"
          variant="ghost"
          icon="i-lucide-chevron-left"
          :label="backTo.label"
          class="mx-1"
        />
      </div>
      <slot />
    </main>

    <TabBar class="md:hidden" />
  </div>
</template>
