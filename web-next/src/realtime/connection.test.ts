import { beforeEach, expect, test, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { handleEventsStream } from '@/client/msw.gen'
import { connect, isConnected, on, onResync } from '@/realtime/connection'
import { useAuthStore } from '@/stores/auth'
import { serveSession } from '@/test/app'
import { problem } from '@/test/fixtures'
import { openEventStream, serveEventStream } from '@/test/realtime'
import { server } from '@/test/server'

beforeEach(() => {
  setActivePinia(createPinia())
  useAuthStore().setToken('token-1')
})

test('after a drop, the stream resumes where it stopped and asks for a refetch', async () => {
  const onEvent = vi.fn()
  const resync = vi.fn()
  const offs = [on('want_updated', onEvent), onResync(resync)]
  const stream = openEventStream()
  await expect.poll(() => isConnected.value).toBe(true)
  stream.send('want_updated', { id: 'want-1' }, 'event-7')
  await expect.poll(() => onEvent.mock.calls.length).toBe(1)
  expect(resync).not.toHaveBeenCalled()

  useAuthStore().setToken('token-2')
  stream.drop()
  await expect.poll(() => stream.requests.length, { timeout: 3000 }).toBe(2)
  await expect.poll(() => resync.mock.calls.length).toBe(1)

  const [, second] = stream.requests
  expect(new URL(second.url).searchParams.get('session')).toBe('session-1')
  expect(second.headers.get('Last-Event-ID')).toBe('event-7')
  expect(second.headers.get('Authorization')).toBe('Bearer token-2')
  offs.forEach((off) => off())
})

test('a gap the server could not replay asks for a refetch', async () => {
  const resync = vi.fn()
  const off = onResync(resync)
  const stream = openEventStream()
  await expect.poll(() => isConnected.value).toBe(true)

  stream.send('resume_gap', {})

  await expect.poll(() => resync.mock.calls.length).toBe(1)
  off()
})

test('a stream refused for an old token fetches a new one and connects', async () => {
  const session = serveSession({ signedIn: true })
  const stream = serveEventStream()
  server.use(handleEventsStream(() => problem(401, 'Unauthorized'), { once: true }))
  connect()

  await expect.poll(() => isConnected.value, { timeout: 3000 }).toBe(true)
  expect(session.refreshes).toBe(1)
  expect(stream.requests[0].headers.get('Authorization')).toBe(`Bearer ${session.token}`)
})

test('a signed-out tab coming back to the front opens no stream', async () => {
  const stream = serveEventStream()
  document.dispatchEvent(new Event('visibilitychange'))
  await new Promise((r) => setTimeout(r, 50))
  expect(stream.requests).toHaveLength(0)
})
