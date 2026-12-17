import { afterEach, expect, test, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { refreshAccessToken } from '@/lib/authRefresh'
import { useAuthStore } from '@/stores/auth'
import { serveSession } from '@/test/app'

afterEach(() => vi.unstubAllGlobals())

test('a refresh waits for the lock that another tab holds', async () => {
  setActivePinia(createPinia())
  const session = serveSession({ signedIn: true })
  let release = () => {}
  const held = new Promise<void>((resolve) => (release = resolve))
  vi.stubGlobal('navigator', {
    locks: {
      request: async (_name: string, fn: () => Promise<unknown>) => {
        await held
        return fn()
      },
    },
  })

  const refreshed = refreshAccessToken()
  await new Promise((r) => setTimeout(r, 20))
  expect(session.refreshes).toBe(0)

  release()
  expect(await refreshed).toBe('refreshed')
  expect(session.refreshes).toBe(1)
  expect(useAuthStore().token).toBe('token-1')
})

test('signing out while a refresh is in flight stays signed out', async () => {
  setActivePinia(createPinia())
  serveSession({ signedIn: true })
  const auth = useAuthStore()
  auth.setToken('token-0')

  const refreshed = refreshAccessToken()
  auth.clearLocal()

  expect(await refreshed).toBe('rejected')
  expect(auth.isAuthenticated).toBe(false)
})
