import { expect, onTestFinished, test, vi } from 'vitest'
import { openSseStream } from '@/lib/sseClient'

// Opens, then never sends anything, like a socket lost while asleep.
function silentServer() {
  const signals: AbortSignal[] = []
  const fetchFn = vi.fn(async (_url: unknown, init?: RequestInit) => {
    const signal = init!.signal!
    signals.push(signal)
    return new Response(
      new ReadableStream({
        start: (c) => signal.addEventListener('abort', () => c.error(new Error('aborted'))),
      }),
    )
  })
  return { signals, fetchFn: fetchFn as typeof fetch }
}

const handlers = {
  buildUrl: () => '/events',
  getAuthToken: () => 'token',
  onEvent: () => {},
  onStatus: () => {},
}

test('a connection that goes silent is dropped and reopened', async () => {
  const { signals, fetchFn } = silentServer()
  const stream = openSseStream({ ...handlers, idleTimeoutMs: 30, baseRetryMs: 1, fetchFn })

  await expect.poll(() => signals.length).toBe(2)
  expect(signals[0].aborted).toBe(true)

  stream.close()
  expect(signals.at(-1)!.aborted).toBe(true)
})

test('waking up replaces a connection that missed a ping, and keeps one that did not', async () => {
  const { signals, fetchFn } = silentServer()
  const stream = openSseStream({ ...handlers, wakeSilenceMs: 50, baseRetryMs: 1, fetchFn })
  onTestFinished(() => stream.close())
  await expect.poll(() => signals.length).toBe(1)

  stream.wake()
  expect(signals[0].aborted).toBe(false)

  await new Promise((r) => setTimeout(r, 70))
  stream.wake()
  expect(signals[0].aborted).toBe(true)
  await expect.poll(() => signals.length).toBe(2)
})

test('waking up retries a failed connection at once', async () => {
  const fetchFn = vi.fn(async () => new Response(null, { status: 502 }))
  const stream = openSseStream({ ...handlers, baseRetryMs: 60_000, maxRetryMs: 60_000, fetchFn })
  onTestFinished(() => stream.close())
  await expect.poll(() => fetchFn.mock.calls.length).toBe(1)
  await new Promise((r) => setTimeout(r, 10))

  stream.wake()
  await expect.poll(() => fetchFn.mock.calls.length).toBe(2)
})
