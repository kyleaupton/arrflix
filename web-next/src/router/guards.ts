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
    /** The permission key a user needs to open the page. Applies to child routes too. */
    requires?: string
  }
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
      if (meta.requires && !auth.can(meta.requires)) return { path: '/' }
    }
    return true
  })
}
