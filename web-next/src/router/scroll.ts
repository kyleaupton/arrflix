import type { Router, RouterScrollBehavior } from 'vue-router'

// The router saves and restores the window's scroll position. On a desktop the
// operator's page scrolls inside its panel instead, so that position is kept
// here, by the page's place in the browser's history.
const panelTops = new Map<number, number>()
let place: number | undefined

function panel(): HTMLElement | null {
  const page = document.getElementById('page')
  return page && getComputedStyle(page).overflowY === 'auto' ? page : null
}

export function installPanelScroll(router: Router): void {
  router.beforeResolve(() => {
    const top = panel()?.scrollTop
    if (place !== undefined && top !== undefined) panelTops.set(place, top)
  })
  router.afterEach(() => {
    place = history.state?.position
  })
}

export const scrollBehavior: RouterScrollBehavior = async (to, from, saved) => {
  if (!saved) {
    if (to.path === from.path) return false
    if (to.hash) return { el: to.hash }
  }
  const inPanel = panel()
  const scroller = inPanel ?? document.documentElement
  const top = inPanel ? (saved && place !== undefined && panelTops.get(place)) || 0 : saved?.top
  await scrollOnceTallEnough(scroller, top ?? 0)
  return false
}

// A page that is still loading is too short to scroll to where the user was.
// Keeps trying for a second, or until the user scrolls or goes elsewhere.
async function scrollOnceTallEnough(scroller: Element, top: number) {
  const done = new AbortController()
  for (const event of ['wheel', 'touchstart', 'pointerdown', 'keydown', 'popstate']) {
    window.addEventListener(event, () => done.abort(), { passive: true, signal: done.signal })
  }
  const deadline = performance.now() + 1000
  while (!done.signal.aborted) {
    scroller.scrollTop = top
    if (Math.abs(scroller.scrollTop - top) < 2 || performance.now() > deadline) break
    await new Promise(requestAnimationFrame)
  }
  done.abort()
}
