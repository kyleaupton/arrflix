import { onTestFinished } from 'vitest'
import { HttpResponse } from 'msw'
import { cleanup, render } from '@testing-library/vue'
import { createPinia, setActivePinia } from 'pinia'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { createMemoryHistory, createRouter, type RouteRecordRaw } from 'vue-router'
import ui from '@nuxt/ui/vue-plugin'
import App from '@/App.vue'
import { client } from '@/client/client.gen'
import {
  handleAuthLogin,
  handleAuthLogout,
  handleAuthMe,
  handleAuthRefresh,
  handleBootstrapGet,
  handleDownloadJobsList,
  handleNotificationsUnreadCount,
  handleRequestsList,
  handleUnmatchedFilesList,
} from '@/client/msw.gen'
import type { MeResponse } from '@/client/types.gen'
import { installAuthInterceptor } from '@/lib/authInterceptor'
import { startSession } from '@/lib/startSession'
import { reset } from '@/realtime/connection'
import { routes } from '@/router'
import { installGuards } from '@/router/guards'
import { bootstrap, me, problem, unmatchedFiles } from './fixtures'
import { server } from './server'

/**
 * Boots the whole app at a path, in the order `main.ts` does. Nothing carries
 * over from an earlier boot, so calling it again in one test is a page reload:
 * only what the server remembers survives. `extraRoutes` adds test pages next to
 * the app's own.
 */
export async function bootApp(at = '/', extraRoutes: RouteRecordRaw[] = []) {
  cleanup()
  reset()
  useToast().clear()
  client.interceptors.response.clear()
  client.setConfig({ headers: { Authorization: null } })

  const pinia = createPinia()
  setActivePinia(pinia)
  const history = createMemoryHistory()
  history.replace(at)
  const router = createRouter({ history, routes: [...routes, ...extraRoutes] })
  installGuards(router)
  installAuthInterceptor()
  onTestFinished(() => {
    reset()
    client.interceptors.response.clear()
  })

  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(App, {
    global: { plugins: [pinia, router, [VueQueryPlugin, { queryClient }], ui] },
  })
  await startSession()
  return { router, queryClient }
}

/**
 * Serves the session endpoints as the API does: signing in starts a session,
 * refreshing mints the next access token while it lasts, and only the newest
 * access token is accepted. Starts signed out unless told otherwise.
 */
export function serveSession(options: { signedIn?: boolean; me?: Partial<MeResponse> } = {}) {
  let issued = 0
  const session = {
    signedIn: options.signedIn ?? false,
    token: null as string | null,
    refreshes: 0,
    issue() {
      session.token = `token-${++issued}`
      return session.token
    },
    /** Ages out the access token. The session itself stays valid. */
    expireToken() {
      session.token = null
    },
    /** Whether a request carries the newest access token. */
    accepts(request: Request) {
      const sent = request.headers.get('Authorization')
      return session.token !== null && sent === `Bearer ${session.token}`
    },
  }
  server.use(
    handleAuthLogin(async ({ request }) => {
      const { password } = await request.json()
      if (password !== 'password') return problem(401, 'Unauthorized', 'invalid credentials')
      session.signedIn = true
      return HttpResponse.json({ token: session.issue() })
    }),
    handleAuthRefresh(() => {
      session.refreshes++
      if (!session.signedIn) return problem(401, 'Unauthorized', 'invalid refresh token')
      return HttpResponse.json({ token: session.issue() })
    }),
    handleAuthLogout(() => {
      session.signedIn = false
      return new HttpResponse(null, { status: 204 })
    }),
    // The frame's counts, with nothing waiting.
    handleRequestsList({ body: [] }),
    handleDownloadJobsList({ body: [] }),
    handleUnmatchedFilesList({ body: unmatchedFiles(0) }),
    handleNotificationsUnreadCount({ body: { count: 0 } }),
    handleBootstrapGet(() => HttpResponse.json(bootstrap())),
    handleAuthMe(({ request }) =>
      session.accepts(request) ? HttpResponse.json(me(options.me)) : problem(401, 'Unauthorized'),
    ),
  )
  return session
}
