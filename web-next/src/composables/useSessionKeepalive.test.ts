import { afterEach, expect, test, vi } from 'vitest'
import { fireEvent } from '@testing-library/vue'
import { handleAuthRefresh } from '@/client/msw.gen'
import { useSessionKeepalive } from '@/composables/useSessionKeepalive'
import { useAuthStore } from '@/stores/auth'
import { serveSession } from '@/test/app'
import { problem } from '@/test/fixtures'
import { renderWithApp } from '@/test/render'
import { server } from '@/test/server'

const Page = { setup: () => useSessionKeepalive(), render: () => null }

afterEach(() => vi.useRealTimers())

test('returning to the app refreshes the session, at most once a minute', async () => {
  const session = serveSession({ signedIn: true })
  renderWithApp(Page)

  await fireEvent.focus(window)
  await fireEvent.focus(window)
  await expect.poll(() => useAuthStore().token).toBe('token-1')
  expect(session.refreshes).toBe(1)

  vi.setSystemTime(Date.now() + 61_000)
  await fireEvent.focus(window)
  await expect.poll(() => useAuthStore().token).toBe('token-2')
})

test('a refresh that fails on return does not sign the user out', async () => {
  const answered = vi.fn(() => problem(503, 'Service Unavailable'))
  server.use(handleAuthRefresh(answered))
  renderWithApp(Page)

  await fireEvent.focus(window)
  await expect.poll(() => answered.mock.calls.length).toBe(1)
  expect(useAuthStore().isAuthenticated).toBe(true)
})
