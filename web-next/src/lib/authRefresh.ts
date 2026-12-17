// Session refresh: the single choke point that trades the HttpOnly refresh
// cookie for a fresh in-memory access token. Used at startup, by the 401
// interceptor, the resume keepalive and the event stream, so it must be safe to
// call concurrently from anywhere.
//
// Two layers of coordination keep concurrent refreshes from racing two
// rotations of the same secret. The server treats a spent secret as stolen and
// revokes the whole session:
//   1. in-tab single-flight — N simultaneous 401s await one refresh, not N.
//   2. cross-tab mutual exclusion via the Web Locks API — at most one tab in
//      the browser refreshes at a time; the others run afterward against the
//      always-current cookie, so each rotation is a valid sequential one. The
//      lock is per origin, so another app on this host doesn't share it; the
//      server accepts the previous secret for 60s, which covers that race.

import { authRefresh } from '@/client/sdk.gen'
import { isProblem } from '@/lib/api'
import { useAuthStore } from '@/stores/auth'

const REFRESH_LOCK = 'arrflix-auth-refresh'

/**
 * `rejected`: the server refused the cookie, so the session is over.
 * `unavailable`: no answer either way (offline, or the server is restarting), so
 * the session may well still be good.
 */
export type RefreshResult = 'refreshed' | 'rejected' | 'unavailable'

// Everything that needs a token waits for this one request, and a phone coming
// back from sleep can leave a request hanging for a minute. Well inside the 60s in
// which the server still accepts the old secret, so trying again is safe.
const REFRESH_TIMEOUT_MS = 15_000

let inFlight: Promise<RefreshResult> | null = null

async function runRefresh(): Promise<RefreshResult> {
  const auth = useAuthStore()
  const wasSignedIn = auth.isAuthenticated
  try {
    const res = await authRefresh<true>({
      throwOnError: true,
      signal: AbortSignal.timeout(REFRESH_TIMEOUT_MS),
    })
    // Signing out while this was in flight wins: the token must not revive it.
    if (wasSignedIn && !auth.isAuthenticated) return 'rejected'
    auth.setToken(res.data.token)
    return 'refreshed'
  } catch (err) {
    if (!isProblem(err) || err.status !== 401) return 'unavailable'
    if (auth.isAuthenticated) auth.expire()
    return 'rejected'
  }
}

async function withCrossTabLock(fn: () => Promise<RefreshResult>): Promise<RefreshResult> {
  // Web Locks is absent on older Safari (< 15.4); there we fall back to in-tab
  // single-flight only and lean on the server's 60s rotation grace for the
  // rare cross-tab race.
  if (typeof navigator === 'undefined' || !('locks' in navigator)) {
    return fn()
  }
  const ok = await navigator.locks.request(REFRESH_LOCK, fn)
  return ok
}

/**
 * Rotate the session and store a fresh in-memory access token. A rejected
 * refresh ends a signed-in session, so callers never sign out themselves.
 * Single-flighted within the tab and mutually exclusive across tabs.
 */
export function refreshAccessToken(): Promise<RefreshResult> {
  if (inFlight) return inFlight
  inFlight = withCrossTabLock(runRefresh).finally(() => {
    inFlight = null
  })
  return inFlight
}
