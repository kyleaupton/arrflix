import { bootstrapGet } from '@/client/sdk.gen'
import { isProblem } from '@/lib/api'
import { refreshAccessToken } from '@/lib/authRefresh'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

/**
 * Boots the session from the HttpOnly refresh cookie. A valid cookie mints an
 * in-memory access token; a refused one starts the app signed out, and the
 * router guard leads to /login. Router guards wait for either outcome.
 *
 * With no usable answer from the server the app is marked unreachable instead,
 * since showing sign-in would suggest the session was lost. Call again to retry.
 */
export async function startSession(): Promise<void> {
  const auth = useAuthStore()
  const app = useAppStore()
  try {
    const result = await refreshAccessToken()
    if (result === 'unavailable') {
      app.unreachable = true
      return
    }
    const { data } = await bootstrapGet<true>({
      throwOnError: true,
      signal: AbortSignal.timeout(15_000),
    })
    app.setFromBootstrap(data)
    if (result === 'refreshed') await auth.fetchMe()
  } catch (err) {
    auth.clearLocal()
    if (!isProblem(err) || err.status !== 401) {
      app.unreachable = true
      return
    }
  }
  app.unreachable = false
  app.isReady = true
}
