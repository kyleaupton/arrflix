import type { Router } from 'vue-router'
import { watch } from 'vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

declare module 'vue-router' {
  interface RouteMeta {
    /** Opens without a session. */
    public?: boolean
    /** The first-run setup page. */
    setup?: boolean
    /** The permission a user needs to open the page, or a list to hold any one of. Applies to child routes too. */
    requires?: string | string[]
    /** Starts with artwork that runs to the top edge, behind any bar there. Keep text below --page-top. The page is inset
     *  from a phone's notch, so widen the artwork by --page-left and --page-right. */
    artwork?: boolean
    /** The link to mark as current, for a page whose address isn't below it. */
    place?: string
  }
}

/** Whether the signed-in user holds a page's `requires`. */
export function holdsAny(requires: string | string[] | undefined): boolean {
  return requires === undefined || [requires].flat().some(useAuthStore().can)
}

// The initial navigation starts before the session is known.
async function appReady() {
  const app = useAppStore()
  if (app.isReady) return
  await new Promise<void>((resolve) => {
    const unwatch = watch(
      () => app.isReady,
      (ready) => {
        if (!ready) return
        unwatch()
        resolve()
      },
    )
  })
}

export function installGuards(router: Router): void {
  router.beforeEach(async (to) => {
    const auth = useAuthStore()
    const app = useAppStore()
    await appReady()

    if (app.needsSetup && !to.meta.setup) return { path: '/setup' }
    if (!app.needsSetup && to.meta.setup) return { path: '/login' }
    if (to.meta.public) return true

    if (!auth.isAuthenticated) {
      return { path: '/login', query: { redirect: to.fullPath } }
    }

    // This is a UX guard, not a security boundary: the API is fail-closed, so it
    // only avoids opening a page whose requests would all answer 403.
    for (const { meta } of to.matched) {
      if (!holdsAny(meta.requires)) return { path: '/' }
    }
    return true
  })
}
