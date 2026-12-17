import { onMounted, onUnmounted } from 'vue'

// More than a browser's toolbars take up, less than any keyboard.
const KEYBOARD_MIN = 120

/**
 * Publishes the part of the screen the on-screen keyboard leaves free, as
 * `--visible-height` and `--keyboard` (the space below it). Both are unset while
 * there is no keyboard.
 *
 * iOS lays the keyboard over the page without resizing anything, then scrolls the
 * page to show the field in use, even when the field is in a sheet above it. A
 * sheet moves clear of the keyboard by itself, so that scroll is prevented.
 */
export function useVisibleArea(): void {
  const area = window.visualViewport
  if (!area) return
  const root = document.documentElement

  // Read before the keyboard opens: afterwards iOS can report only the part above it.
  let full = window.innerHeight
  let width = window.innerWidth
  let open = false
  let behindSheet: number | undefined

  // iOS also scrolls the page to bring the next field to the middle of the visible
  // area. Scrolling the sheet to put it there first leaves iOS nothing to do.
  function centre(field: Element) {
    const { top, height } = field.getBoundingClientRect()
    field
      .closest('[role=dialog] .overflow-y-auto')
      ?.scrollBy(0, top + height / 2 - area!.height / 2)
  }

  function onFocus({ target }: FocusEvent) {
    if (open) {
      if (behindSheet !== undefined) centre(target as Element)
      return
    }
    const locked = getComputedStyle(document.body).overflow === 'hidden'
    full = window.innerHeight
    behindSheet = locked ? window.scrollY : undefined
    if (!locked || !(target instanceof HTMLElement) || !target.matches('input, textarea')) return
    // iOS leaves the page alone if the field is somewhere the keyboard won't cover
    // when it takes focus.
    const up = target.getBoundingClientRect().top - window.innerHeight / 4
    if (up <= 0) return
    target.style.transform = `translateY(${-up}px)`
    requestAnimationFrame(() => (target.style.transform = ''))
  }

  function update() {
    if (window.innerWidth !== width) {
      width = window.innerWidth
      full = window.innerHeight
    }
    // Zooming in shrinks the visible area too.
    const covered = area!.scale === 1 && full - area!.height > KEYBOARD_MIN
    if (!covered) {
      if (open) {
        root.style.removeProperty('--visible-height')
        root.style.removeProperty('--keyboard')
      }
      open = false
      return
    }

    if (behindSheet !== undefined && window.scrollY !== behindSheet) {
      window.scrollTo(0, behindSheet)
    }
    root.style.setProperty('--visible-height', `${area!.height}px`)
    root.style.setProperty('--keyboard', `${Math.max(0, full - area!.height - area!.offsetTop)}px`)
    if (!open) {
      open = true
      const field = document.activeElement
      requestAnimationFrame(() => field?.scrollIntoView({ block: 'nearest' }))
    }
  }

  onMounted(() => {
    document.addEventListener('focusin', onFocus)
    area.addEventListener('resize', update)
    area.addEventListener('scroll', update)
  })
  onUnmounted(() => {
    document.removeEventListener('focusin', onFocus)
    area.removeEventListener('resize', update)
    area.removeEventListener('scroll', update)
  })
}
