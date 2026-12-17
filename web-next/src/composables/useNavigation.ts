import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { MATCHING, SECTIONS, type NavGroup, type NavLink } from '@/lib/navigation'
import { holdsAny } from '@/router/guards'
import { useWaitingCounts } from './useWaitingCounts'

/**
 * Which links to show and which one is current. Whether a user may open a page
 * is read off its route, the same place the route guard reads it, so a link and
 * the guard can't disagree.
 */
export function useNavigation() {
  const router = useRouter()
  const route = useRoute()
  const counts = useWaitingCounts()

  // A title is a page of the library without its address saying so.
  const place = computed(() => route.meta.place ?? route.path)
  const isWithin = (to: string) => place.value === to || place.value.startsWith(`${to}/`)
  const isCurrent = (to: string) => (to === '/' ? place.value === '/' : isWithin(to))

  function canOpen(to: string) {
    const { matched } = router.resolve(to)
    return matched.length > 0 && matched.every(({ meta }) => holdsAny(meta.requires))
  }

  const visible = (links: NavLink[]) =>
    links.filter(
      ({ to }) =>
        canOpen(to) && (to !== MATCHING.to || counts.value[MATCHING.to].count > 0 || isCurrent(to)),
    )
  const visibleGroups = (groups: NavGroup[]) =>
    groups
      .map((group) => ({ ...group, links: visible(group.links) }))
      .filter((group) => group.links.length > 0)

  const section = computed(() => {
    const found = SECTIONS.find(({ to }) => isWithin(to))
    return found && { ...found, groups: visibleGroups(found.groups) }
  })

  return { counts, isCurrent, visible, visibleGroups, section }
}
