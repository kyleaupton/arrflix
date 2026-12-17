import { expect, test, vi } from 'vitest'
import { openSseStream } from '@/lib/sseClient'

test('a connection that goes silent is dropped and reopened', async () => {
  const signals: AbortSignal[] = []
  // Opens, then never sends anything, like a socket lost while asleep.
  const fetchFn = vi.fn(async (_url: unknown, init?: RequestInit) => {
    const signal = init!.signal!
    signals.push(signal)
    return new Response(
      new ReadableStream({
        start: (c) => signal.addEventListener('abort', () => c.error(new Error('aborted'))),
      }),
    )
  })
  const stream = openSseStream({
    buildUrl: () => '/events',
    getAuthToken: () => 'token',
    onEvent: () => {},
    onStatus: () => {},
    idleTimeoutMs: 30,
    baseRetryMs: 1,
    fetchFn: fetchFn as typeof fetch,
  })

  await expect.poll(() => signals.length).toBe(2)
  expect(signals[0].aborted).toBe(true)

  stream.close()
  expect(signals.at(-1)!.aborted).toBe(true)
})
